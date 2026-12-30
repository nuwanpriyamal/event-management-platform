package app_test

import (
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/nuwanpriyamal/event-management-platform/internal/testkit"
)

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
