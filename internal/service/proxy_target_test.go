package service

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"strings"
	"testing"
)

// 本文件钉住"系统代理启用时创建期 DNS 预检放行解析失败"的契约
// （[03 §4.3] 的处置表例外）：
//
//   - 代理启用 + DNS 失败 → **放行**（计划能创建），并记 `dns_lookup_failed_proxy_allowed`；
//   - 无代理 + DNS 失败 → 行为与改造前完全一致（`invalid_url`，不落库）；
//   - 代理**不放宽 SSRF 边界**：localhost/内网字面量与解析成功的内网地址仍拒绝。
//
// 解析器全部注入（[12 §5.2] 的 T3），不依赖外网 DNS。

// proxyForTest 是测试用的系统代理地址。
const proxyForTest = "http://127.0.0.1:7890"

// TestPlanCreate_ProxyAllowsDNSFailure 验证代理启用时解析失败不再拦住计划创建。
func TestPlanCreate_ProxyAllowsDNSFailure(t *testing.T) {
	env := newPlanTestEnv(t, func(deps *Deps) {
		deps.Resolver = failingResolver()
		deps.ProxyURL = proxyForTest
	})

	view, err := env.svc.PlanCreate(context.Background(), baseRequest())
	if err != nil {
		t.Fatalf("代理启用时 DNS 解析失败应放行，实际错误 = %v", err)
	}
	if view.ID == "" {
		t.Fatal("放行后计划没有 ID")
	}
	if n := env.countPlans(t); n != 1 {
		t.Fatalf("放行后库里 %d 条计划，期望 1 条", n)
	}
}

// TestPlanCreate_NoProxyStillRejectsDNSFailure 验证无代理时行为不变（回归）。
func TestPlanCreate_NoProxyStillRejectsDNSFailure(t *testing.T) {
	env := newPlanTestEnv(t, func(deps *Deps) {
		deps.Resolver = failingResolver()
	})

	_, err := env.svc.PlanCreate(context.Background(), baseRequest())
	if err == nil {
		t.Fatal("无代理时 DNS 解析失败应当拒绝")
	}
	if got := CodeOf(err); got != CodeInvalidURL {
		t.Fatalf("错误码 = %s，期望 %s", got, CodeInvalidURL)
	}
	if n := env.countPlans(t); n != 0 {
		t.Fatalf("被拒绝的计划落库了 %d 条", n)
	}
}

// TestPlanCreate_ProxyAllowsEmptyResolution 验证"解析器成功但返回空列表"
// 与解析失败同口径：代理启用时放行，无代理时仍拒绝。
func TestPlanCreate_ProxyAllowsEmptyResolution(t *testing.T) {
	emptyResolver := func(ctx context.Context, host string) ([]net.IP, error) {
		return nil, nil
	}

	t.Run("代理启用放行", func(t *testing.T) {
		env := newPlanTestEnv(t, func(deps *Deps) {
			deps.Resolver = emptyResolver
			deps.ProxyURL = proxyForTest
		})
		if _, err := env.svc.PlanCreate(context.Background(), baseRequest()); err != nil {
			t.Fatalf("代理启用时空解析结果应放行，实际错误 = %v", err)
		}
	})

	t.Run("无代理拒绝", func(t *testing.T) {
		env := newPlanTestEnv(t, func(deps *Deps) {
			deps.Resolver = emptyResolver
		})
		_, err := env.svc.PlanCreate(context.Background(), baseRequest())
		if err == nil {
			t.Fatal("无代理时空解析结果应当拒绝")
		}
		if got := CodeOf(err); got != CodeInvalidURL {
			t.Fatalf("错误码 = %s，期望 %s", got, CodeInvalidURL)
		}
	})
}

// TestPlanCreate_ProxyDoesNotAllowPrivateTargets 验证代理只放宽"解析失败"：
// 字面量与**解析成功**的内网地址仍拒绝（SSRF 边界不因代理放宽）。
func TestPlanCreate_ProxyDoesNotAllowPrivateTargets(t *testing.T) {
	cases := []struct {
		name     string
		mutate   func(*CreatePlanRequest)
		resolver HostResolver
	}{
		{name: "解析到内网", resolver: fixedResolver("10.1.2.3")},
		{name: "多地址中任一命中", resolver: fixedResolver("93.184.216.34", "192.168.1.9")},
		{name: "localhost 字面量", mutate: func(r *CreatePlanRequest) {
			r.URL = "http://localhost:8080/a.mp4"
		}},
		{name: "私有网段字面量", mutate: func(r *CreatePlanRequest) {
			r.URL = "http://192.168.1.5/a.mp4"
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newPlanTestEnv(t, func(deps *Deps) {
				deps.ProxyURL = proxyForTest
				if tc.resolver != nil {
					deps.Resolver = tc.resolver
				}
			})
			req := baseRequest()
			if tc.mutate != nil {
				tc.mutate(&req)
			}

			_, err := env.svc.PlanCreate(context.Background(), req)
			if err == nil {
				t.Fatal("内网目标不应因代理启用而被接受")
			}
			if got := CodeOf(err); got != CodeBlockedLocalTarget {
				t.Fatalf("错误码 = %s，期望 %s", got, CodeBlockedLocalTarget)
			}
			if n := env.countPlans(t); n != 0 {
				t.Fatalf("被拒绝的计划落库了 %d 条", n)
			}
		})
	}
}

// TestPlanCreate_DNSAllowedLogHasNoSecret 验证放行日志的事件名可检索，
// 且**不泄漏**媒体地址里的签名参数（[12 §3.3] 的 E3）。
func TestPlanCreate_DNSAllowedLogHasNoSecret(t *testing.T) {
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	env := newPlanTestEnv(t, func(deps *Deps) {
		deps.Resolver = failingResolver()
		deps.ProxyURL = proxyForTest
	})
	req := baseRequest()
	req.URL = "https://cdn.example.com/video.mp4?token=SECRET-SIGNATURE"

	if _, err := env.svc.PlanCreate(context.Background(), req); err != nil {
		t.Fatalf("代理启用时 DNS 解析失败应放行，实际错误 = %v", err)
	}

	line := buf.String()
	if !strings.Contains(line, "event=dns_lookup_failed_proxy_allowed") {
		t.Fatalf("日志缺少放行事件 dns_lookup_failed_proxy_allowed: %s", line)
	}
	if strings.Contains(line, "SECRET-SIGNATURE") {
		t.Fatalf("日志泄漏了媒体地址的签名参数: %s", line)
	}
}
