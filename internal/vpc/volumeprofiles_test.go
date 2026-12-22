package vpc

import (
	"context"
	"net/http"
	"testing"
)

func TestVolumeProfilesReadBootAndDataLimitsFromTheAPI(t *testing.T) {
	a, c := newBMAPI(t)
	rng := func(min, max int) map[string]any {
		return map[string]any{"type": "range", "min": min, "max": max, "step": 1}
	}
	profile := func(name string, boot, data map[string]any) map[string]any {
		return map[string]any{"name": name, "family": "tiered", "boot_capacity": boot, "capacity": data}
	}
	a.handle("/v1/volume/profiles", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("start") == "" {
			reply(w, 200, map[string]any{"profiles": []any{profile("general-purpose", rng(10, 250), rng(10, 16000))},
				"next": map[string]any{"href": "http://x/v1/volume/profiles?start=p2&limit=50"}})
			return
		}
		reply(w, 200, map[string]any{"profiles": []any{
			profile("sdp", rng(1, 32000), rng(1, 32000)),
			profile("fixed", map[string]any{"type": "fixed", "value": 100}, map[string]any{"type": "enum", "values": []int{50, 200, 100}}),
		}})
	})
	got, err := c.VolumeProfiles(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []VolumeLimits{
		{Name: "general-purpose", BootMinGB: 10, BootMaxGB: 250, DataMinGB: 10, DataMaxGB: 16000},
		{Name: "sdp", BootMinGB: 1, BootMaxGB: 32000, DataMinGB: 1, DataMaxGB: 32000},
		{Name: "fixed", BootMinGB: 100, BootMaxGB: 100, DataMinGB: 50, DataMaxGB: 200},
	}
	if len(got) != len(want) {
		t.Fatalf("profiles %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("profile %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}
