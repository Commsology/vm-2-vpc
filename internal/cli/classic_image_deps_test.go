package cli

import (
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/classic"
	"github.com/neil1taylor/vm-2-vpc/internal/engine"
)

// A local command reads a Classic server by image with the same constructions v2vd uses, so the real dependencies carry
// both the image calls and the Object Storage client.
func TestDefaultDepsCarryTheClassicImageReaders(t *testing.T) {
	d := DefaultDeps()
	if d.NewClassicImage == nil || d.NewObjectStore == nil {
		t.Fatalf("NewClassicImage nil: %v, NewObjectStore nil: %v", d.NewClassicImage == nil, d.NewObjectStore == nil)
	}
}

// The move actions of a local command are built with the command line's own constructors for the image calls and the
// object store, not left empty.
func TestLocalMoveDepsPassTheClassicImageReaders(t *testing.T) {
	var gotCfg classic.Config
	var gotRegion, gotInstance, gotKey string
	s := &session{d: Deps{
		Getenv: func(string) string { return "" },
		NewClassicImage: func(cfg classic.Config) (engine.ClassicImageAPI, error) {
			gotCfg = cfg
			return nil, nil
		},
		NewObjectStore: func(region, instance, key string) (engine.ClassicObjects, error) {
			gotRegion, gotInstance, gotKey = region, instance, key
			return nil, nil
		},
	}, dataDir: t.TempDir()}
	md := s.moveDeps()
	if md.NewClassicImage == nil || md.NewObjectStore == nil {
		t.Fatal("the move actions have no image reader or object store")
	}
	if _, err := md.NewClassicImage(classic.Config{COSAPIKey: "k"}); err != nil || gotCfg.COSAPIKey != "k" {
		t.Fatalf("%v %+v", err, gotCfg)
	}
	if _, err := md.NewObjectStore("eu-de", "inst", "key"); err != nil || gotRegion != "eu-de" || gotInstance != "inst" || gotKey != "key" {
		t.Fatalf("%v %s %s %s", err, gotRegion, gotInstance, gotKey)
	}
}
