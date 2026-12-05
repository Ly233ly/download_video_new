package eagle

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// newTestClient 起一个本机 httptest 服务器并返回指向它的客户端。
func newTestClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return New(WithBaseURL(server.URL))
}

func writeJSON(t *testing.T, w http.ResponseWriter, status int, payload map[string]any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		t.Fatalf("写响应失败：%v", err)
	}
}

func TestAvailable_V2Success(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2/app/info" {
			t.Errorf("期望 /api/v2/app/info，实际 %s", r.URL.Path)
		}
		writeJSON(t, w, http.StatusOK, map[string]any{"status": "success", "data": map[string]any{"version": "4.0"}})
	})

	if !client.Available(context.Background()) {
		t.Fatal("v2 接口正常时应判定可用")
	}
}

func TestAvailable_FallsBackToLegacyEndpoint(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/app/info" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.URL.Path != "/api/application/info" {
			t.Errorf("期望回退到 /api/application/info，实际 %s", r.URL.Path)
		}
		writeJSON(t, w, http.StatusOK, map[string]any{"status": "success"})
	})

	if !client.Available(context.Background()) {
		t.Fatal("旧接口正常时应判定可用")
	}
}

func TestAvailable_UnavailableWhenConnectionFails(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		writeJSON(t, w, http.StatusInternalServerError, map[string]any{"status": "error"})
	})

	if client.Available(context.Background()) {
		t.Fatal("Eagle 返回错误时不得判定可用")
	}
}

func TestAddFromPath_SendsPathAndReturnsID(t *testing.T) {
	var received map[string]any
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v2/item/add" {
			t.Errorf("期望 POST /api/v2/item/add，实际 %s %s", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Fatalf("解析请求失败：%v", err)
		}
		writeJSON(t, w, http.StatusOK, map[string]any{
			"status": "success",
			"data":   map[string]any{"id": "EG1"},
		})
	})

	id, err := client.AddFromPath(context.Background(), `E:\下载\留底下载器\已完成\作者 · 标题.mp4`, "https://example.com/post/1")
	if err != nil {
		t.Fatalf("导入失败：%v", err)
	}
	if id != "EG1" {
		t.Fatalf("期望条目 id EG1，实际 %q", id)
	}
	if received["name"] != "作者 · 标题" {
		t.Fatalf("期望 name 去掉扩展名，实际 %v", received["name"])
	}
	if received["website"] != "https://example.com/post/1" {
		t.Fatalf("website 未透传：%v", received["website"])
	}
}

func TestAddFromPath_FallsBackToLegacyEndpoint(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/item/add" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.URL.Path != "/api/item/addFromPath" {
			t.Errorf("期望回退到 /api/item/addFromPath，实际 %s", r.URL.Path)
		}
		writeJSON(t, w, http.StatusOK, map[string]any{"status": true, "data": map[string]any{"itemId": "EG2"}})
	})

	id, err := client.AddFromPath(context.Background(), `C:\tmp\a.mp4`, "")
	if err != nil {
		t.Fatalf("导入失败：%v", err)
	}
	if id != "EG2" {
		t.Fatalf("期望回退接口返回的 EG2，实际 %q", id)
	}
}

func TestAddFromPath_ReportsRejectionMessage(t *testing.T) {
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(t, w, http.StatusOK, map[string]any{"status": "error", "message": "文件不存在"})
	})

	_, err := client.AddFromPath(context.Background(), `C:\tmp\missing.mp4`, "")
	if !errors.Is(err, ErrImport) {
		t.Fatalf("期望 ErrImport，实际 %v", err)
	}
	if !strings.Contains(err.Error(), "文件不存在") {
		t.Fatalf("错误信息应包含 Eagle 的原因，实际 %v", err)
	}
}

func TestUpdateSource_NoOpWhenEmpty(t *testing.T) {
	called := false
	client := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		called = true
	})
	if err := client.UpdateSource(context.Background(), "", "https://example.com"); err != nil {
		t.Fatalf("空 id 不应发请求：%v", err)
	}
	if called {
		t.Fatal("空 id 不应发请求")
	}
}

func TestNew_RejectsNonLoopbackBaseURL(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("非回环地址应 panic")
		}
	}()
	New(WithBaseURL("http://192.168.1.10:41595"))
}
