package media

import (
	"bytes"
	"io"
	"testing"
)

// 视频号带回的解密测试（[06 §8.1]、[11] T-WX-17/T-WX-18）。
//
// ⚠️ **诚实性**：本实现的读出顺序是 `rsl[255] → rsl[0]`（微信变体，[06 §8.1] 的 D5），
// 与 Bob Jenkins 公布的 ISAAC64 标准实现**相反**。下面的向量来自用户自有的 1.6.3
// 参考实现及其真机下载成功佐证，**不是**公共领域的标准测试向量，
// 也**不得**被“修正”成标准向量——那会直接解出错误的文件头。

// wechatPlainForTest 造一段可辨认的明文（前 8 字节是签名，便于断言错位）。
func wechatPlainForTest(size int) []byte {
	plain := make([]byte, size)
	copy(plain, []byte("WECHATPL"))
	for i := 8; i < size; i++ {
		plain[i] = byte('A' + i%23)
	}
	return plain
}

// wechatCipherForTest 用同一份密钥流加密前缀，供测试造密文（只 XOR 前 131072 字节）。
func wechatCipherForTest(plain []byte, seed uint64) []byte {
	cipher := append([]byte(nil), plain...)
	limit := int64(len(cipher))
	if limit > wechatEncryptedPrefix {
		limit = wechatEncryptedPrefix
	}
	stream := newWechatKeystream(seed)
	for i := int64(0); i < limit; i++ {
		cipher[i] ^= stream.nextByte()
	}
	return cipher
}

// decryptWithChunk 按固定块大小流式解密，返回结果。
func decryptWithChunk(t *testing.T, cipher []byte, seed uint64, offset int64, chunk int) []byte {
	t.Helper()
	reader := newWechatDecryptReader(bytes.NewReader(cipher), seed, offset)
	out := &bytes.Buffer{}
	buf := make([]byte, chunk)
	for {
		n, err := reader.Read(buf)
		if n > 0 {
			out.Write(buf[:n])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("解密读取出错: %v", err)
		}
	}
	return out.Bytes()
}

// 测试向量：`Isaac64(1)` 的前三个 u64（[06 §8.1]、[11] T-WX-17）。
func TestWechatIsaac64_ReferenceVectors(t *testing.T) {
	want := [3]uint64{0xE19ED5D2CA98AF2D, 0xA7A18D07CAB39B52, 0xA0AB0232D180AF14}
	stream := newIsaac64(1)
	for i, expected := range want {
		if got := stream.nextU64(); got != expected {
			t.Fatalf("第 %d 个 u64 = %#016x，期望 %#016x（微信变体向量，见文件头）", i+1, got, expected)
		}
	}
}

// 重填边界：读出按 rsl[255] → rsl[0] 递减，读到 rsl[0] 之后立刻重填。
//
// 这三个值取自**同一次**参考实现运行（第 256/257/258 个字），用来钉住“递减 + 重填”
// 这一步——前三个字的向量钉不住重填时机。
func TestWechatIsaac64_RefillBoundary(t *testing.T) {
	want := [3]uint64{0xC3BEE27657F8EB68, 0x4F248BABBF324897, 0x419FB0ECFDD719E5}
	stream := newIsaac64(1)
	for i := 0; i < 255; i++ {
		stream.nextU64()
	}
	for i, expected := range want {
		if got := stream.nextU64(); got != expected {
			t.Fatalf("第 %d 个字（跨重填边界）= %#016x，期望 %#016x", 256+i, got, expected)
		}
	}
}

// 分块无关性：同一密文按 1 KB / 64 KB / 131072 B 三种切法解密，结果逐字节相同（D8）。
func TestWechatDecrypt_ChunkIndependent(t *testing.T) {
	plain := wechatPlainForTest(int(wechatEncryptedPrefix) + 777)
	cipher := wechatCipherForTest(plain, 394253653)

	baseline := decryptWithChunk(t, cipher, 394253653, 0, 4096)
	if !bytes.Equal(baseline, plain) {
		t.Fatalf("整体解密结果与明文不一致（前 16 字节 %x vs %x）", baseline[:16], plain[:16])
	}
	for _, chunk := range []int{1024, 64 * 1024, int(wechatEncryptedPrefix)} {
		got := decryptWithChunk(t, cipher, 394253653, 0, chunk)
		if !bytes.Equal(got, plain) {
			t.Fatalf("按 %d 字节分块解密的结果与明文不一致", chunk)
		}
	}
}

// 尾部保明文：超过 131072 字节的部分**逐字节不变**（D6）。
func TestWechatDecrypt_TailStaysPlain(t *testing.T) {
	plain := wechatPlainForTest(int(wechatEncryptedPrefix) + 1024)
	cipher := wechatCipherForTest(plain, 0x9E3779B97F4A7C13)

	got := decryptWithChunk(t, cipher, 0x9E3779B97F4A7C13, 0, 8192)
	tail := got[wechatEncryptedPrefix:]
	if !bytes.Equal(tail, plain[wechatEncryptedPrefix:]) {
		t.Fatal("超过 131072 字节的尾部被改动，违反“尾部保明文”")
	}
	// 夹具本身必须是“真的加密过”的前缀，否则上面的尾部断言会因为整份内容都没变而空虚成立。
	if bytes.Equal(cipher[:wechatEncryptedPrefix], plain[:wechatEncryptedPrefix]) {
		t.Fatal("测试夹具没有加密前缀，尾部断言不成立")
	}
	if !bytes.Equal(got[:wechatEncryptedPrefix], plain[:wechatEncryptedPrefix]) {
		t.Fatal("前缀没有被解密回明文")
	}
}

// 错误密钥不复原：首 131072 字节与正确明文不同（[11] T-WX-18）。
func TestWechatDecrypt_WrongKeyDoesNotRestore(t *testing.T) {
	plain := wechatPlainForTest(4096)
	cipher := wechatCipherForTest(plain, 1)

	wrong := decryptWithChunk(t, cipher, 2, 0, 4096)
	if bytes.Equal(wrong[:64], plain[:64]) {
		t.Fatal("错误种子解出的前 64 字节与明文相同，向量或密钥流有问题")
	}
}

// 短于 131072 字节的文件**整段**解密（[06 §12] 的 W8）。
func TestWechatDecrypt_ShortFileFullyDecrypted(t *testing.T) {
	plain := wechatPlainForTest(4096)
	cipher := wechatCipherForTest(plain, 42)

	got := decryptWithChunk(t, cipher, 42, 0, 1024)
	if !bytes.Equal(got, plain) {
		t.Fatal("短文件没有被完整解密")
	}
}

// 从偏移恢复：跳过对应字节数的密钥流后，接出来的字节与整体解密同偏移处一致（D8）。
func TestWechatDecrypt_ResumeOffsetMatchesFull(t *testing.T) {
	const seed = uint64(394253653)
	plain := wechatPlainForTest(int(wechatEncryptedPrefix) + 512)
	cipher := wechatCipherForTest(plain, seed)
	full := decryptWithChunk(t, cipher, seed, 0, 4096)

	for _, offset := range []int64{1, 1024, wechatEncryptedPrefix - 1, wechatEncryptedPrefix, wechatEncryptedPrefix + 100} {
		got := decryptWithChunk(t, cipher[offset:], seed, offset, 1024)
		if !bytes.Equal(got, full[offset:]) {
			t.Fatalf("从偏移 %d 恢复的结果与整体解密不一致", offset)
		}
	}
}
