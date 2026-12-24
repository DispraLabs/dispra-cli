package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func placed(key string, list []any, total, size, page, pages int, next string) map[string]any {
	return map[string]any{key: list, "pagination": map[string]any{"total": total, "page_size": size, "current_page": page, "total_pages": pages, "has_more": next != "", "next_cursor": next}}
}

func TestListsSayWhichPageTheyAre(t *testing.T) {
	f := newFakeAPI(t)
	dep := []any{map[string]any{"dep": "dep_2", "state": "live", "branch": "main", "sha": "0123456789abcdef", "created_at": 1796465702}}
	f.on("GET /v1/cloud/services/svc_1/deployments", func(r *http.Request) (int, any) {
		if r.URL.Query().Get("page") == "7" {
			return 200, placed("deployments", dep, 132, 20, 7, 7, "")
		}
		return 200, placed("deployments", dep, 132, 20, 1, 7, "2.abc")
	})
	code, o, e := f.dcloud(t, "deployments", "api")
	if code != 0 || !strings.Contains(o, "dep_2") || !strings.Contains(e, "Page 1 of 7 · 132 in all") || !strings.Contains(e, "--page 2") {
		t.Fatalf("%d %q %q", code, o, e)
	}
	code, _, e = f.dcloud(t, "deployments", "api", "--page", "7")
	if code != 0 || !strings.Contains(e, "Page 7 of 7") || strings.Contains(e, "Next page") {
		t.Fatalf("the last page: %d %q", code, e)
	}
	code, o, _ = f.dcloud(t, "--json", "deployments", "api")
	if code != 0 || !strings.Contains(o, `"total":132`) || !strings.Contains(o, `"next_cursor":"2.abc"`) {
		t.Fatalf("json: %d %q", code, o)
	}
}

func TestLogPagesByNumber(t *testing.T) {
	f := newFakeAPI(t)
	f.on("GET /v1/cloud/projects/prj_1/logs", placed("items", []any{map[string]any{"ts": "2026-12-20T10:00:00Z", "level": "info", "message": "hello"}}, 10000, 50, 3, 200, "pg.4.9"))
	code, o, e := f.dcloud(t, "logs", "--page=3")
	if code != 0 || !strings.Contains(o, "hello") || !strings.Contains(e, "Page 3 of 200+ · 10000+ lines") || !strings.Contains(e, "--cursor pg.4.9") {
		t.Fatalf("%d %q %q", code, o, e)
	}
	if c := f.called("GET /v1/cloud/projects/prj_1/logs")[0]; !strings.Contains(c, "page=3") {
		t.Fatalf("asked %s", c)
	}
	if code, _, _ := f.dcloud(t, "logs", "--page=0"); code == 0 {
		t.Fatal("page 0 was taken")
	}
}

// Every project and service is found, however many there are: the API answers at most a hundred at a time.
func TestNamesAreFoundPastTheFirstPage(t *testing.T) {
	f := newFakeAPI(t)
	f.on("GET /v1/cloud/environments/env_1/services", func(r *http.Request) (int, any) {
		if r.URL.Query().Get("cursor") == "2.x" {
			return 200, placed("services", []any{map[string]any{"svc": "svc_101", "name": "late"}}, 101, 100, 2, 2, "")
		}
		list := []any{}
		for i := 1; i <= 100; i++ {
			list = append(list, map[string]any{"svc": fmt.Sprint("svc_", i), "name": fmt.Sprint("s", i)})
		}
		return 200, placed("services", list, 101, 100, 1, 2, "2.x")
	})
	f.on("GET /v1/cloud/services/svc_101/deployments", placed("deployments", []any{}, 0, 20, 1, 1, ""))
	if code, _, e := f.dcloud(t, "deployments", "late"); code != 0 || !strings.Contains(e, "late was never deployed") {
		t.Fatalf("%d %q", code, e)
	}
}
