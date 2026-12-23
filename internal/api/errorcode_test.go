package api

import (
	"net/http"
	"testing"
)

// An error always has a business code: the API's own, or one that says what a bare answer (a proxy's page) means.
func TestErrorAlwaysHasACode(t *testing.T) {
	for _, c := range []struct {
		status     int
		body, want string
	}{
		{404, `{"data":null,"code":"PROJECT_NOT_FOUND","message":"m","metadata":{}}`, "PROJECT_NOT_FOUND"},
		{502, "<html>Bad gateway</html>", "BAD_GATEWAY"},
		{503, "", "SERVICE_UNAVAILABLE"},
		{500, `{"message":"m"}`, "INTERNAL_ERROR"},
		{418, "", "REQUEST_REFUSED"},
	} {
		if e := ErrorFrom(&http.Response{StatusCode: c.status, Header: http.Header{}}, []byte(c.body)); e.Code != c.want {
			t.Errorf("%d %q: %q, want %q", c.status, c.body, e.Code, c.want)
		}
	}
}
