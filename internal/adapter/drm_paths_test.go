package adapter

// 本文件覆盖 [14 §5.5] 两个扩展侧通道（`pageData.request` 与 `pageData.hooks[]`）
// 的可选 `drmPaths` 声明：语义与 `pageData.drmPaths` 完全一致（路径命中即视为 DRM，
// 扩展不下载、不绕过），因此校验走同一套路径方言（A-119：写了就起作用）。
//
// 声明是两端共享的事实源（A-105）：扩展侧按 `pageData.request.drmPaths` 与
// `pageData.hooks[i].drmPaths` 读取，桌面端严格解析必须认得这两个键，否则会直接
// 拒收整份声明（未知字段在加载期报错）。

import (
	"reflect"
	"strings"
	"testing"
)

// drmHookStream 是 pageData.hooks[].streams 的最小合法条目：hook 至少要有一条
// 流目录（否则产不出候选，A-119）。
const drmHookStream = `{"role":"video","path":"video","urlPaths":["play_addr.url_list[0]"]}`

// pageDataHookDecl 拼一份只含 pageData.hooks 的声明片段：hook 的取值来源就是被
// 拦截的响应本身，pageData 顶层不需要 globals / scriptMarkers。
func pageDataHookDecl(hook string) string {
	return `"pageData":{"hooks":[` + hook + `]}`
}

// TestLoad_AcceptsRequestAndHookDRMPaths 正向用例：两个通道的 `drmPaths` 都是**可选**
// 声明，合法形态必须加载通过并逐字段解析出来（A-105：两端共享的事实源不得被静默
// 丢弃）；不声明时字段保持缺省，生成物因此不会多出这个键。
func TestLoad_AcceptsRequestAndHookDRMPaths(t *testing.T) {
	t.Run("pageData.request.drmPaths", func(t *testing.T) {
		set, err := loadDecl(t, pageDataRequestDecl(pageDataRequestJSON(`,"drmPaths":["drm.pssh","files.hls_cenc"]`)))
		if err != nil {
			t.Fatalf("合法声明加载失败（[14 §5.5] 不该误伤）：%v", err)
		}
		a, ok := set.ByID("example")
		if !ok {
			t.Fatal("加载成功但拿不到适配器")
		}
		if a.PageData == nil || a.PageData.Request == nil {
			t.Fatalf("pageData.request 没有被解析出来：%+v", a.PageData)
		}
		if want := []string{"drm.pssh", "files.hls_cenc"}; !reflect.DeepEqual(a.PageData.Request.DRMPaths, want) {
			t.Errorf("pageData.request.drmPaths = %v，期望 %v", a.PageData.Request.DRMPaths, want)
		}
	})

	t.Run("pageData.hooks[].drmPaths", func(t *testing.T) {
		set, err := loadDecl(t, pageDataHookDecl(`{"urlPattern":"detail","drmPaths":["video.drm","play_addr.pssh"],"streams":[`+drmHookStream+`]}`))
		if err != nil {
			t.Fatalf("合法声明加载失败（[14 §5.5] 不该误伤）：%v", err)
		}
		a, ok := set.ByID("example")
		if !ok {
			t.Fatal("加载成功但拿不到适配器")
		}
		if a.PageData == nil || len(a.PageData.Hooks) != 1 {
			t.Fatalf("pageData.hooks 没有被解析出来：%+v", a.PageData)
		}
		if want := []string{"video.drm", "play_addr.pssh"}; !reflect.DeepEqual(a.PageData.Hooks[0].DRMPaths, want) {
			t.Errorf("pageData.hooks[0].drmPaths = %v，期望 %v", a.PageData.Hooks[0].DRMPaths, want)
		}
	})

	t.Run("两个通道都不声明时保持缺省", func(t *testing.T) {
		set, err := loadDecl(t, pageDataRequestDecl(pageDataRequestJSON("")))
		if err != nil {
			t.Fatalf("合法声明加载失败：%v", err)
		}
		a, _ := set.ByID("example")
		if a.PageData == nil || a.PageData.Request == nil {
			t.Fatalf("pageData.request 没有被解析出来：%+v", a.PageData)
		}
		if a.PageData.Request.DRMPaths != nil {
			t.Errorf("没声明 pageData.request.drmPaths 却被解析出 %v", a.PageData.Request.DRMPaths)
		}

		set, err = loadDecl(t, pageDataHookDecl(`{"urlPattern":"detail","streams":[`+drmHookStream+`]}`))
		if err != nil {
			t.Fatalf("合法声明加载失败：%v", err)
		}
		a, _ = set.ByID("example")
		if a.PageData == nil || len(a.PageData.Hooks) != 1 {
			t.Fatalf("pageData.hooks 没有被解析出来：%+v", a.PageData)
		}
		if a.PageData.Hooks[0].DRMPaths != nil {
			t.Errorf("没声明 pageData.hooks[0].drmPaths 却被解析出 %v", a.PageData.Hooks[0].DRMPaths)
		}
	})
}

// TestLoad_RejectsBadRequestAndHookDRMPaths 反向用例：每条只坏一处，错误信息必须
// 能看出是**哪一条**（沿用本包既有测试的断言风格：字段路径 + 依据）。
func TestLoad_RejectsBadRequestAndHookDRMPaths(t *testing.T) {
	cases := []struct {
		name string
		body string
		want []string
	}{
		{
			name: "request.drmPaths 项为空",
			body: pageDataRequestDecl(pageDataRequestJSON(`,"drmPaths":[""]`)),
			want: []string{"pageData.request.drmPaths[0]", "空路径"},
		},
		{
			name: "request.drmPaths 路径语法非法（连续的点）",
			body: pageDataRequestDecl(pageDataRequestJSON(`,"drmPaths":["a..b"]`)),
			want: []string{"pageData.request.drmPaths[0]", "空的段"},
		},
		{
			name: "hooks[].drmPaths 项为空",
			body: pageDataHookDecl(`{"urlPattern":"detail","drmPaths":[""],"streams":[` + drmHookStream + `]}`),
			want: []string{"pageData.hooks[0].drmPaths[0]", "空路径"},
		},
		{
			name: "hooks[].drmPaths 路径语法非法（下标未闭合）",
			body: pageDataHookDecl(`{"urlPattern":"detail","drmPaths":["a["],"streams":[` + drmHookStream + `]}`),
			want: []string{"pageData.hooks[0].drmPaths[0]", "下标"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadDecl(t, tc.body)
			if err == nil {
				t.Fatalf("非法声明却加载成功（[14 §5.5] / 契约 A-119）：%s", tc.body)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("错误里应指出 %q，实际：%v", want, err)
				}
			}
			// 报错要能定位到适配器，沿用 A-116 的口径。
			if !strings.Contains(err.Error(), "example") {
				t.Errorf("错误里应指出适配器 id，实际：%v", err)
			}
		})
	}
}
