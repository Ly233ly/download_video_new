package media

import "testing"

// TestResolveManifestURL_InheritQuery 覆盖清单地址查询串的继承规则：
// 清单里的地址不带查询串时继承 base 的查询串（签名清单的实际形态，
// 如 Adobe CCV 的 `?hdnts=st%3D...~hmac%3D...`）；自带查询串时用自己的。
func TestResolveManifestURL_InheritQuery(t *testing.T) {
	// 签名参数保持原样编码：`%3D` / `%7E` 不得被 decode 后重排。
	const signedBase = "https://cdn-prod-ccv.adobe.com/VW5KyGUwVmM/rend/master.m3u8" +
		"?hdnts=st%3D1%7Eexp%3D2%7Ehmac%3Dab%2Fcd"

	cases := []struct {
		name string
		base string
		ref  string
		want string
	}{
		{
			name: "相对路径继承查询串",
			base: signedBase,
			ref:  "hls_720/index.m3u8",
			want: "https://cdn-prod-ccv.adobe.com/VW5KyGUwVmM/rend/hls_720/index.m3u8" +
				"?hdnts=st%3D1%7Eexp%3D2%7Ehmac%3Dab%2Fcd",
		},
		{
			name: "base 无查询串时结果无查询串",
			base: "https://cdn.example.com/hls/master.m3u8",
			ref:  "v/720.m3u8",
			want: "https://cdn.example.com/hls/v/720.m3u8",
		},
		{
			name: "地址自带查询串时只用自己的",
			base: "https://cdn.example.com/hls/master.m3u8?token=abc",
			ref:  "v/720.m3u8?x=1",
			want: "https://cdn.example.com/hls/v/720.m3u8?x=1",
		},
		{
			name: "绝对地址无查询串时同样继承",
			base: "https://cdn.example.com/hls/master.m3u8?token=abc",
			ref:  "https://cdn.example.com/other/v.m3u8",
			want: "https://cdn.example.com/other/v.m3u8?token=abc",
		},
		{
			name: "绝对地址自带查询串时保留自己的",
			base: "https://cdn.example.com/hls/master.m3u8?token=abc",
			ref:  "https://cdn.example.com/other/v.m3u8?x=1",
			want: "https://cdn.example.com/other/v.m3u8?x=1",
		},
		{
			name: "../ 上跳的相对路径同样继承",
			base: "https://cdn.example.com/hls/rend/master.m3u8?token=abc",
			ref:  "../v/720.m3u8",
			want: "https://cdn.example.com/hls/v/720.m3u8?token=abc",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveManifestURL(tc.base, tc.ref); got != tc.want {
				t.Fatalf("resolveManifestURL(%q, %q) = %q，期望 %q", tc.base, tc.ref, got, tc.want)
			}
		})
	}
}

// TestResolveManifestURL_NoBase 是回归用例：没有清单地址时保持
// 「原样返回 reference」的既有行为。
func TestResolveManifestURL_NoBase(t *testing.T) {
	if got, want := resolveManifestURL("", "v/720.m3u8"), "v/720.m3u8"; got != want {
		t.Fatalf("resolveManifestURL(\"\", ...) = %q，期望 %q", got, want)
	}
}
