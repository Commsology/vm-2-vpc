package api

import (
	"reflect"
	"strings"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/moves"
	"github.com/neil1taylor/vm-2-vpc/internal/plan"
)

// The package mirrors the bare metal check may use come from the operator's settings file only. No request, plan or
// proposal may carry a host that lengthens that list, so none of them has a field that could hold one.
func TestNoRequestOrPlanFieldCanCarryAPackageMirror(t *testing.T) {
	seen := map[reflect.Type]bool{}
	var walk func(path string, ty reflect.Type)
	walk = func(path string, ty reflect.Type) {
		for ty.Kind() == reflect.Pointer || ty.Kind() == reflect.Slice || ty.Kind() == reflect.Array || ty.Kind() == reflect.Map {
			ty = ty.Elem()
		}
		if ty.Kind() != reflect.Struct || seen[ty] {
			return
		}
		seen[ty] = true
		for i := 0; i < ty.NumField(); i++ {
			f := ty.Field(i)
			name := strings.ToLower(f.Name + " " + f.Tag.Get("json") + " " + f.Tag.Get("yaml"))
			for _, word := range []string{"mirror", "packagesource", "aptsource", "package-source", "allowhost", "allowlist"} {
				if strings.Contains(name, word) {
					t.Errorf("%s.%s can carry a package mirror from a request", path, f.Name)
				}
			}
			walk(path+"."+f.Name, f.Type)
		}
	}
	walk("StartRequest", reflect.TypeOf(StartRequest{}))
	walk("Plan", reflect.TypeOf(plan.Plan{}))
	walk("ProposeRequest", reflect.TypeOf(moves.ProposeRequest{}))
	walk("BatchRequest", reflect.TypeOf(BatchRequest{}))
}
