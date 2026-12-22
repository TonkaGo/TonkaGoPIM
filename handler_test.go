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

func TestPagesHaveEveryElementOfTheirScripts(t *testing.T) {
	if serve(http.MethodGet, "/static/pim.css", "").Code != http.StatusOK {
		t.Fatal("no stylesheet")
	}
	for _, entry := range adminPages {
		page := serve(http.MethodGet, strings.TrimPrefix(entry.Route(), adminRoute), "")
		if page.Code != http.StatusOK || strings.Count(page.Body.String(), `aria-current="page"`) != 1 {
			t.Fatal(entry.Key, page.Code)
		}
		for _, name := range []string{"common", entry.Key} {
			script := serve(http.MethodGet, "/static/"+name+".js", "")
			if script.Code != http.StatusOK || !strings.Contains(page.Body.String(), "/static/"+name+".js") {
				t.Fatal(entry.Key, name, script.Code)
			}
			for _, match := range regexp.MustCompile(`\bel\("([a-z-]+)"\)`).FindAllStringSubmatch(script.Body.String(), -1) {
				if !strings.Contains(page.Body.String(), `id="`+match[1]+`"`) {
					t.Errorf("the page %s has no element %s", entry.Key, match[1])
				}
			}
		}
	}
}

func TestRoutesRefuse(t *testing.T) {
	for path, want := range map[string]int{
		"GET /api/import": http.StatusMethodNotAllowed, "GET /api/read": http.StatusMethodNotAllowed, "POST /api/classes": http.StatusMethodNotAllowed,
		"POST /api/product": http.StatusMethodNotAllowed, "GET /api/variants": http.StatusMethodNotAllowed, "GET /api/product": http.StatusInternalServerError,
		"GET /nope": http.StatusNotFound, "GET /static/../bundle.go": http.StatusNotFound, "GET /static/embed.go": http.StatusNotFound,
		// Without a host the import is not available.
		"POST /api/import": http.StatusInternalServerError, "GET /api/channels": http.StatusInternalServerError,
		"POST /api/channels": http.StatusMethodNotAllowed, "GET /api/channels/save": http.StatusMethodNotAllowed, "GET /api/channels/delete": http.StatusMethodNotAllowed,
		"POST /api/channels/export": http.StatusMethodNotAllowed, "POST /api/channels/report": http.StatusMethodNotAllowed,
	} {
		method, route, _ := strings.Cut(path, " ")
		if got := serve(method, route, "{}").Code; got != want {
			t.Errorf("%s = %d, want %d", path, got, want)
		}
	}
}
