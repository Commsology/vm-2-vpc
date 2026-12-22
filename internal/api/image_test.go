package api

import (
	"strings"
	"testing"
	"time"

	"github.com/neil1taylor/vm-2-vpc/internal/plan"
	"github.com/neil1taylor/vm-2-vpc/internal/store"
)

const imageSigned = "https://s3.eu-de.example/bucket/noble.qcow2?X-Amz-Signature=SECRET123&X-Amz-Expires=3600"

func imagePlan(url string) plan.Plan {
	p := ovaPlan(url)
	p.Kind, p.OVA = plan.SourceImage, nil
	p.Image = &plan.OVA{URL: url, Format: "qcow2", VirtualBytes: 10 << 30}
	return p
}

// An image plan's link is as secret as an OVA's: no answer shows its query.
func TestNoAnswerShowsTheDiskImageQuery(t *testing.T) {
	e := newEnv(t, 0)
	if err := e.st.SavePlan(store.SavedPlan{ID: "p1", Created: time.Now().UTC(), Plan: imagePlan(imageSigned)}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SaveRecord(store.Record{ID: "m1", Plan: imagePlan(imageSigned), Outcome: store.Outcome{Status: store.StatusFailed}}); err != nil {
		t.Fatal(err)
	}
	answers := map[string]string{
		"GET /plans":    get(e.h, "/plans").Body.String(),
		"GET /plans/p1": get(e.h, "/plans/p1").Body.String(),
		"GET /moves":    get(e.h, "/moves").Body.String(),
		"GET /moves/m1": get(e.h, "/moves/m1").Body.String(),
		"check inline":  post(e.h, "/plans/check", mustJSON(t, imagePlan(imageSigned))).Body.String(),
		"start inline":  post(e.h, "/moves", `{"mode":"cold","plan":`+mustJSON(t, imagePlan(imageSigned))+`}`).Body.String(),
		"start by id":   post(e.h, "/moves", `{"mode":"cold","planId":"p1"}`).Body.String(),
	}
	for name, body := range answers {
		if strings.Contains(body, "SECRET123") || strings.Contains(body, "X-Amz") {
			t.Errorf("%s shows the query: %s", name, body)
		}
	}
	if !strings.Contains(answers["GET /plans/p1"], "https://s3.eu-de.example/bucket/noble.qcow2") {
		t.Fatalf("the link without its query is missing: %s", answers["GET /plans/p1"])
	}
	if got, _ := e.st.LoadPlan("p1"); got.Plan.Image.URL != imageSigned {
		t.Fatalf("the stored plan lost its full link: %q", got.Plan.Image.URL)
	}
}

// A move started by the id of a saved image plan, and an edited copy of it, get the saved link and its checks.
func TestAnImageMoveStartedByIdGetsTheFullLink(t *testing.T) {
	e := newEnv(t, 0)
	if err := e.st.SavePlan(store.SavedPlan{ID: "p1", Created: time.Now().UTC(), Plan: imagePlan(imageSigned)}); err != nil {
		t.Fatal(err)
	}
	srv := &Server{d: e.deps}
	got, _, ok := srv.planToStart(StartRequest{Mode: plan.ModeCold, PlanID: "p1"})
	if !ok || got.Image == nil || got.Image.URL != imageSigned {
		t.Fatalf("the engine would get %v %+v", ok, got.Image)
	}
	shown := imagePlan(imageSigned).Redacted()
	edited, _, ok := srv.planToStart(StartRequest{Mode: plan.ModeCold, PlanID: "p1", Plan: &shown})
	if !ok || edited.Image.URL != imageSigned || edited.Image.Format != "qcow2" {
		t.Fatalf("an edited plan got %v %+v", ok, edited.Image)
	}
}
