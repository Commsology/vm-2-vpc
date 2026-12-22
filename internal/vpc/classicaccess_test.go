package vpc

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/IBM/go-sdk-core/v5/core"
)

func TestClassicAccessReadsTheVPC(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/vpcs", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"vpcs": []map[string]any{
			{"id": "vpc-1", "name": "linked", "classic_access": true},
			{"id": "vpc-2", "name": "apart", "classic_access": false},
		}})
	})
	mux.HandleFunc("/v1/vpcs/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		access := r.URL.Path == "/v1/vpcs/vpc-1"
		_ = json.NewEncoder(w).Encode(map[string]any{"id": r.URL.Path[len("/v1/vpcs/"):], "classic_access": access})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c, err := newSDKClientAt(srv.URL+"/v1", "eu-de", &core.NoAuthAuthenticator{})
	if err != nil {
		t.Fatal(err)
	}
	var _ ClassicAccessReader = c
	for name, want := range map[string]bool{"linked": true, "apart": false} {
		got, err := c.ClassicAccess(context.Background(), name)
		if err != nil || got != want {
			t.Errorf("%s: got %v, %v; want %v", name, got, err, want)
		}
	}
	if _, err := c.ClassicAccess(context.Background(), "nowhere"); err == nil {
		t.Error("a VPC that does not exist was read")
	}
}
