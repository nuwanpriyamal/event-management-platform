package app_test

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/nuwanpriyamal/event-management-platform/internal/testkit"
)

// Redaction only works if every success body goes through authz.Respond.
// Fail the build if a handler writes JSON any other way.
func TestHandlersOnlyWriteThroughRespond(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	bypass := regexp.MustCompile(`json\.NewEncoder\(w\)|json\.Marshal\(.*\)\s*;?\s*w\.Write|w\.Write\(`)
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(src), "\n") {
			if bypass.MatchString(line) && !strings.Contains(line, "api.Spec") {
				t.Errorf("%s:%d writes a response body without authz.Respond: %s", f, i+1, strings.TrimSpace(line))
			}
		}
	}
}

// Every route the server registers is documented, and every documented
// operation is served. (Request/response shapes are checked on every call
// the other tests make, by the testkit client.)
func TestRoutesMatchSpec(t *testing.T) {
	e := testkit.Start(t)
	served := map[string]bool{}
	norm := regexp.MustCompile(`\{[^}]+\}`)
	err := chi.Walk(e.Handler.(chi.Routes), func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		route = strings.TrimSuffix(route, "/")
		route = strings.ReplaceAll(route, "/*", "")
		served[method+" "+norm.ReplaceAllString(route, "{}")] = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	documented := map[string]bool{}
	for path, item := range e.Spec.Paths.Map() {
		for method := range item.Operations() {
			documented[method+" "+norm.ReplaceAllString(path, "{}")] = true
		}
	}
	for k := range served {
		if !documented[k] {
			t.Errorf("served but not documented: %s", k)
		}
	}
	for k := range documented {
		if !served[k] {
			t.Errorf("documented but not served: %s", k)
		}
	}
}
