package tonkagopim

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func serve(method, path, body string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	Bundle().AdminHandler().ServeHTTP(recorder, httptest.NewRequest(method, adminRoute+path, strings.NewReader(body)))
	return recorder
}

func TestPageHasEveryElementOfTheScript(t *testing.T) {
	page := serve(http.MethodGet, "", "")
	script := serve(http.MethodGet, "/static/import.js", "")
	if page.Code != http.StatusOK || script.Code != http.StatusOK || serve(http.MethodGet, "/static/pim.css", "").Code != http.StatusOK {
		t.Fatal(page.Code, script.Code)
	}
	for _, match := range regexp.MustCompile(`\bel\("([a-z-]+)"\)`).FindAllStringSubmatch(script.Body.String(), -1) {
		if !strings.Contains(page.Body.String(), `id="`+match[1]+`"`) {
			t.Errorf("the page has no element %s", match[1])
		}
	}
}

func TestRoutesRefuse(t *testing.T) {
	for path, want := range map[string]int{
		"GET /api/import": http.StatusMethodNotAllowed, "GET /api/read": http.StatusMethodNotAllowed, "POST /api/classes": http.StatusMethodNotAllowed,
		"GET /nope": http.StatusNotFound, "GET /static/../bundle.go": http.StatusNotFound, "GET /static/embed.go": http.StatusNotFound,
		// Without a host the import is not available.
		"POST /api/import": http.StatusInternalServerError,
	} {
		method, route, _ := strings.Cut(path, " ")
		if got := serve(method, route, "{}").Code; got != want {
			t.Errorf("%s = %d, want %d", path, got, want)
		}
	}
}
