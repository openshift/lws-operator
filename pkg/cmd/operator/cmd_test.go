package operator

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"k8s.io/client-go/rest"
)

func TestShouldSkipAuthenticationLookup(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   bool
	}{
		{
			name:   "OpenShift keeps the lookup",
			status: http.StatusOK,
			body:   `{"kind":"APIResourceList","apiVersion":"v1","groupVersion":"config.openshift.io/v1","resources":[{"name":"clusterversions","kind":"ClusterVersion","namespaced":false,"verbs":["get"]}]}`,
			want:   false,
		},
		{
			name:   "non-OpenShift skips the lookup",
			status: http.StatusNotFound,
			body:   `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"NotFound","code":404}`,
			want:   true,
		},
		{
			name:   "group without ClusterVersion skips the lookup",
			status: http.StatusOK,
			body:   `{"kind":"APIResourceList","apiVersion":"v1","groupVersion":"config.openshift.io/v1","resources":[]}`,
			want:   true,
		},
		{
			name:   "discovery error keeps the lookup",
			status: http.StatusInternalServerError,
			body:   `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"InternalError","code":500}`,
			want:   false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/apis/config.openshift.io/v1" {
					t.Errorf("unexpected request path %q", r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer server.Close()

			if got := shouldSkipAuthenticationLookup(&rest.Config{Host: server.URL}); got != tt.want {
				t.Errorf("shouldSkipAuthenticationLookup() = %v, want %v", got, tt.want)
			}
		})
	}
}
