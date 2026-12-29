package engine

import (
	"strings"
	"testing"
)

// The refusal names only settings that v2vd reads. CLASSIC_USERNAME is not one.
func TestClassicSourceRefusalNamesTheClassicKeyAlone(t *testing.T) {
	r := &run{e: &Engine{}}
	_, err := r.classicSource()
	if err == nil || !strings.Contains(err.Error(), "CLASSIC_API_KEY") || strings.Contains(err.Error(), "CLASSIC_USERNAME") {
		t.Fatalf("the refusal must name CLASSIC_API_KEY and not CLASSIC_USERNAME: %v", err)
	}
}
