package media

import "io"

// 视频号前缀解密（[06 §8.1]，W11 已定）。
//
// 微信视频号的媒体是**加密 MP4**：前 131072 字节用 ISAAC64 流密码加密，其余原样复制。
// 规则是字节级的：没有 KDF、没有 IV、没有盐——`decode_key` 直接就是 ISAAC64 的种子。
//
// ⚠️ **诚实性要求（[06 §8.1]、[11] T-WX-17）**：本实现是 ISAAC64 的**微信变体**，
// 读出顺序是 `rsl[255] → rsl[0]`，与 Bob Jenkins 公布的标准实现的前向读出**相反**。
// 因此本包的测试向量（`Isaac64(1)` 前三个 u64 = 0xE19ED5D2CA98AF2D /
// 0xA7A18D07CAB39B52 / 0xA0AB0232D180AF14）**必然与公共领域的标准 ISAAC64 测试向量不一致**；
// 它的来源是用户自有的 1.6.3 参考实现及其真机下载成功佐证。
// **不得**按“标准实现”把读出顺序“修正”回前向——那会直接解出错误的文件头。
const (
	// wechatEncryptedPrefix 是微信加密的前缀长度（[06 §8.1] 的 D6）。
	//
	// 加密长度按常量写死、**不支持变长前缀**：是否恒为 131072 仍待真实样本统计
	// （[06 §12] 的 W7）。
	wechatEncryptedPrefix int64 = 131072

	// isaac64Golden 是 Jenkins ISAAC64 播种用的黄金比例常量（0x9E3779B97F4A7C13）。
	isaac64Golden uint64 = 0x9E3779B97F4A7C13
)

// isaac64 是 ISAAC64 的微信变体（[06 §8.1] 的 D2~D5）。
//
// 与标准实现唯一的差别是**读出顺序**：这里从 `rsl[255]` 递减读到 `rsl[0]`。
// 播种、生成与状态推进与 Jenkins 的公开规范一致——差别只在“从哪一头取结果”。
type isaac64 struct {
	mem [256]uint64
	rsl [256]uint64
	a   uint64
	b   uint64
	c   uint64
	// index 是下一次读出的下标；播种后从 255 开始递减（D5）。
	index int
}

// newIsaac64 按 [06 §8.1] 的 D2/D3 播种：`rsl[0] = seed`、其余为 0，
// 两轮 mix 播种后调用一次 generate()。
func newIsaac64(seed uint64) *isaac64 {
	x := &isaac64{index: 255}
	x.rsl[0] = seed
	x.seed()
	return x
}

// seed 执行两轮 mix 播种（[06 §8.1] 的 D3）。
//
// 第一轮把 `rsl` 混进工作区并写回 `mem`，第二轮把 `mem` 再混一遍。
// 两轮之后 `mem` 是种子状态，`generate()` 把第一块结果填进 `rsl`。
func (x *isaac64) seed() {
	var values [8]uint64
	for i := range values {
		values[i] = isaac64Golden
	}
	// Jenkins 规范的固定前置：黄金常量自身先混四轮，避免种子过于规整时状态相关性。
	for round := 0; round < 4; round++ {
		isaac64Mix(&values)
	}
	for offset := 0; offset < 256; offset += 8 {
		for i := 0; i < 8; i++ {
			values[i] += x.rsl[offset+i]
		}
		isaac64Mix(&values)
		copy(x.mem[offset:offset+8], values[:])
	}
	for offset := 0; offset < 256; offset += 8 {
		for i := 0; i < 8; i++ {
			values[i] += x.mem[offset+i]
		}
		isaac64Mix(&values)
		copy(x.mem[offset:offset+8], values[:])
	}
	x.generate()
}

// isaac64Mix 是 ISAAC64 的状态混合函数（8 个 64 位字，就地修改）。
func isaac64Mix(v *[8]uint64) {
	a, b, c, d, e, f, g, h := v[0], v[1], v[2], v[3], v[4], v[5], v[6], v[7]
	a -= e
	f ^= h >> 9
	h += a
	b -= f
	g ^= a << 9
	a += b
	c -= g
	h ^= b >> 23
	b += c
	d -= h
	a ^= c << 15
	c += d
	e -= a
	b ^= d >> 14
	d += e
	f -= b
	c ^= e << 20
	e += f
	g -= c
	d ^= f >> 17
	f += g
	h -= d
	e ^= g << 14
	g += h
	v[0], v[1], v[2], v[3], v[4], v[5], v[6], v[7] = a, b, c, d, e, f, g, h
}

// generate 推进 256 步状态并重填 `rsl`（Jenkins ISAAC64 的生成步）。
func (x *isaac64) generate() {
	x.c++
	x.b += x.c
	for i := 0; i < 256; i++ {
		switch i & 3 {
		case 0:
			x.a = ^(x.a ^ (x.a << 21))
		case 1:
			x.a ^= x.a >> 5
		case 2:
			x.a ^= x.a << 12
		default:
			x.a ^= x.a >> 33
		}
		x.a += x.mem[(i+128)&0xff]
		value := x.mem[i]
		mixed := x.mem[(value>>3)&0xff] + x.a + x.b
		x.mem[i] = mixed
		x.b = x.mem[(mixed>>11)&0xff] + value
		x.rsl[i] = x.b
	}
}

// nextU64 按微信变体的读出顺序（`rsl[255] → rsl[0]`）取下一个字（D5）。
func (x *isaac64) nextU64() uint64 {
	result := x.rsl[x.index]
	if x.index == 0 {
		// 回到 0 之后立刻重填，下一次从 rsl[255] 继续递减。
		x.generate()
		x.index = 255
	} else {
		x.index--
	}
	return result
}

// wechatKeystream 把 `nextU64()` 展开成**大端 8 字节**的密钥流（[06 §8.1] 的 D4）。
type wechatKeystream struct {
	isaac *isaac64
	block [8]byte
	// pos 是 `block` 里已消费的字节数；等于 len(block) 时表示需要取下一个 u64。
	pos int
}

func newWechatKeystream(seed uint64) *wechatKeystream {
	// pos 从 8 开始：第一次 nextByte 就取下一块 u64（D4：每块 8 字节大端）。
	return &wechatKeystream{isaac: newIsaac64(seed), pos: 8}
}

// nextByte 返回密钥流的下一个字节。
func (k *wechatKeystream) nextByte() byte {
	if k.pos >= len(k.block) {
		value := k.isaac.nextU64()
		k.block[0] = byte(value >> 56)
		k.block[1] = byte(value >> 48)
		k.block[2] = byte(value >> 40)
		k.block[3] = byte(value >> 32)
		k.block[4] = byte(value >> 24)
		k.block[5] = byte(value >> 16)
		k.block[6] = byte(value >> 8)
		k.block[7] = byte(value)
		k.pos = 0
	}
	b := k.block[k.pos]
	k.pos++
	return b
}

// skip 丢弃 n 个密钥流字节（[06 §8.1] 的 D8：从偏移恢复时跳过对应字节数）。
func (k *wechatKeystream) skip(n int64) {
	for ; n > 0; n-- {
		k.nextByte()
	}
}

// wechatDecryptReader 是**流式**前缀解密器（[06 §8.1] 的 D6/D7/D8）。
//
// 它包在响应体外面，只对“文件偏移 < 131072”的字节做 XOR，之后原样透传——
// 因此下载路径不需要把整文件读进内存，也不需要为解密单独写一遍落盘逻辑。
//
// `startOffset` 是本次字节在文件里的起始偏移（断点续传的续传点）：
// 解密器会先跳过同样多的密钥流字节，保证“同一偏移的密钥流字节恒定”（D8）。
type wechatDecryptReader struct {
	src       io.Reader
	stream    *wechatKeystream
	remaining int64
}

func newWechatDecryptReader(src io.Reader, seed uint64, startOffset int64) *wechatDecryptReader {
	remaining := wechatEncryptedPrefix - startOffset
	if remaining < 0 {
		remaining = 0
	}
	stream := newWechatKeystream(seed)
	if startOffset > 0 {
		stream.skip(minInt64(startOffset, wechatEncryptedPrefix))
	}
	return &wechatDecryptReader{src: src, stream: stream, remaining: remaining}
}

// Read 读一块字节并就地解密其中的前缀部分。
func (r *wechatDecryptReader) Read(p []byte) (int, error) {
	n, err := r.src.Read(p)
	if n > 0 && r.remaining > 0 {
		limit := n
		if int64(limit) > r.remaining {
			limit = int(r.remaining)
		}
		for i := 0; i < limit; i++ {
			p[i] ^= r.stream.nextByte()
		}
		r.remaining -= int64(limit)
	}
	return n, err
}

// minInt64 返回两个 int64 里较小的那个。
func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}
