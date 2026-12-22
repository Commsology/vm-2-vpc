package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/classic"
	"github.com/neil1taylor/vm-2-vpc/internal/help"
	"github.com/neil1taylor/vm-2-vpc/internal/moves"
	"github.com/neil1taylor/vm-2-vpc/internal/sources"
)

const clTestKey = "classic-key-do-not-print-5521"

type fakeClassicAccount struct {
	server classic.Server
	err    error
	asked  []string
	list   []classic.Summary
	more   bool
	limit  int
	// account is what Account answers; accountErr makes it fail; accountCalls counts the reads.
	account      classic.Account
	accountErr   error
	accountCalls int
}

func (f *fakeClassicAccount) Account(context.Context) (classic.Account, error) {
	f.accountCalls++
	return f.account, f.accountErr
}

func (f *fakeClassicAccount) List(_ context.Context, k classic.Kind, limit int) ([]classic.Summary, bool, error) {
	f.asked = append(f.asked, "list "+string(k))
	f.limit = limit
	if f.err != nil {
		return nil, false, f.err
	}
	return f.list, f.more, nil
}

func (f *fakeClassicAccount) ResolveID(_ context.Context, k classic.Kind, ref string) (int, error) {
	f.asked = append(f.asked, string(k)+" "+ref)
	if f.err != nil {
		return 0, f.err
	}
	return f.server.ID, nil
}
func (f *fakeClassicAccount) Describe(context.Context, classic.Kind, int) (classic.Server, error) {
	return f.server, nil
}

func classicEnv(t *testing.T) (*env, *fakeClassicAccount) {
	t.Helper()
	e := newEnv(t, 0)
	f := &fakeClassicAccount{server: classic.Server{ID: 1001, Hostname: "web01", Domain: "example.test", Datacenter: "fra02", Cores: 4, MemoryMB: 8192,
		OS: "Ubuntu 22.04-64 Minimal for VSI", OSCode: "UBUNTU_22_64", PowerState: classic.PowerOn, RootPasswordRecorded: true,
		Disks: []classic.Disk{{Device: "0", Name: "boot", SizeBytes: 25 * gib}, {Device: "1", Name: "data", SizeBytes: 100 * gib}}}}
	e.deps.Moves.NewClassic = func(classic.Config) (moves.Classic, error) { return f, nil }
	e.deps.Moves.Getenv = func(k string) string {
		if k == "CLASSIC_API_KEY" {
			return clTestKey
		}
		return testEnv[k]
	}
	e.h = New(e.deps)
	return e, f
}

func TestClassicVirtualServerLookupAnswersTheDescribeCall(t *testing.T) {
	e, f := classicEnv(t)
	rec := get(e.h, "/classic/virtual-servers?ref=web01")
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	got := decode[map[string]any](t, rec)
	if got["id"] != float64(1001) || got["hostname"] != "web01.example.test" || got["readWay"] != "rescue" || got["disks"] != float64(2) || got["rescueAllowed"] != true {
		t.Fatalf("answer %v", got)
	}
	if strings.Join(f.asked, "|") != "vsi web01" || strings.Contains(rec.Body.String(), clTestKey) {
		t.Fatalf("asked %v body %s", f.asked, rec.Body)
	}
}

func TestClassicBareMetalLookupAsksForABareMetalServer(t *testing.T) {
	e, f := classicEnv(t)
	if rec := get(e.h, "/classic/bare-metal-servers?ref=1001"); rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if strings.Join(f.asked, "|") != "bm 1001" {
		t.Fatalf("asked %v", f.asked)
	}
}

func TestClassicLookupWithoutAServerNameIsRefused(t *testing.T) {
	e, f := classicEnv(t)
	rec := get(e.h, "/classic/virtual-servers")
	if rec.Code != http.StatusBadRequest || len(f.asked) != 0 {
		t.Fatalf("%d %s asked %v", rec.Code, rec.Body, f.asked)
	}
	wantErrorCode(t, decodeError(t, rec), "classic-name-invalid")
}

func TestClassicLookupOfAServerThatIsNotThereIs404(t *testing.T) {
	e, f := classicEnv(t)
	f.err = help.Refusals{help.FromError(help.Errorf("classic-not-found", "nope"))}
	rec := get(e.h, "/classic/virtual-servers?ref=nope")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	wantErrorCode(t, decodeError(t, rec), "classic-not-found")
}

func TestClassicLookupWithNoClassicSettingsIs409(t *testing.T) {
	e := newEnv(t, 0)
	rec := get(e.h, "/classic/virtual-servers?ref=web01")
	if rec.Code != http.StatusConflict {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	wantErrorCode(t, decodeError(t, rec), "source-not-configured")
}

func TestClassicVirtualServerListAnswersOneLinePerServerSortedByName(t *testing.T) {
	e, f := classicEnv(t)
	f.list = []classic.Summary{
		{ID: 1002, Hostname: "web02", Domain: "example.test", Datacenter: "fra02", OS: "Ubuntu", Cores: 2, MemoryMB: 4096, Disks: 1, DiskBytes: 25 * gib, PowerState: classic.PowerOff, PrivateIP: "10.0.0.2"},
		{ID: 1001, Hostname: "Web01", Domain: "example.test", Datacenter: "fra02", OS: "Ubuntu", Cores: 4, MemoryMB: 8192, Disks: 2, DiskBytes: 125 * gib, PowerState: classic.PowerOn, PrivateIP: "10.0.0.1", PublicIP: "203.0.113.1"},
	}
	rec := get(e.h, "/classic/virtual-servers/list")
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	got := decode[map[string]any](t, rec)
	servers, _ := got["servers"].([]any)
	if len(servers) != 2 || got["more"] != false || got["limit"] != float64(500) || f.limit != 500 || strings.Join(f.asked, "|") != "list vsi" {
		t.Fatalf("%v asked %v limit %d", got, f.asked, f.limit)
	}
	first := servers[0].(map[string]any)
	if first["id"] != float64(1001) || first["hostname"] != "Web01.example.test" || first["powerState"] != "on" || first["publicIP"] != "203.0.113.1" ||
		first["privateIP"] != "10.0.0.1" || first["disks"] != float64(2) || first["cores"] != float64(4) || first["os"] != "Ubuntu" {
		t.Fatalf("%v", first)
	}
	if strings.Contains(rec.Body.String(), clTestKey) {
		t.Fatal("the key is in the answer")
	}
}

func TestClassicBareMetalListAsksForBareMetalAndSaysWhenTheListWasCut(t *testing.T) {
	e, f := classicEnv(t)
	f.list, f.more = []classic.Summary{{ID: 2002, Hostname: "db01"}}, true
	rec := get(e.h, "/classic/bare-metal-servers/list")
	got := decode[map[string]any](t, rec)
	if rec.Code != http.StatusOK || got["more"] != true || strings.Join(f.asked, "|") != "list bm" {
		t.Fatalf("%d %s asked %v", rec.Code, rec.Body, f.asked)
	}
}

func TestClassicListOfAnEmptyAccountIsAnEmptyArrayNotNull(t *testing.T) {
	e, _ := classicEnv(t)
	rec := get(e.h, "/classic/virtual-servers/list")
	if !strings.Contains(rec.Body.String(), `"servers":[]`) {
		t.Fatalf("%s", rec.Body)
	}
}

func TestClassicListFailuresKeepTheirStatus(t *testing.T) {
	e, f := classicEnv(t)
	f.err = help.Errorf("classic-access-denied", "api.softlayer.com", 403, "/x")
	rec := get(e.h, "/classic/virtual-servers/list")
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	wantErrorCode(t, decodeError(t, rec), "classic-access-denied")
	f.err = help.Errorf("classic-request-failed", "api.softlayer.com", "HTTP 500")
	rec = get(e.h, "/classic/bare-metal-servers/list")
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	wantErrorCode(t, decodeError(t, rec), "classic-request-failed")
}

func TestClassicListWithNoClassicSettingsIs409(t *testing.T) {
	e := newEnv(t, 0)
	rec := get(e.h, "/classic/virtual-servers/list")
	if rec.Code != http.StatusConflict {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	wantErrorCode(t, decodeError(t, rec), "source-not-configured")
}

func TestClassicListNamesTheAccountAndReadsItOnce(t *testing.T) {
	e, f := classicEnv(t)
	f.account = classic.Account{ID: 1234567, CompanyName: "Example Company"}
	for i := 0; i < 2; i++ {
		got := decode[map[string]any](t, get(e.h, "/classic/virtual-servers/list"))
		acct, _ := got["account"].(map[string]any)
		if acct["id"] != float64(1234567) || acct["name"] != "Example Company" || acct["note"] != nil {
			t.Fatalf("account %v", got["account"])
		}
	}
	if f.accountCalls != 1 {
		t.Fatalf("the account was read %d times", f.accountCalls)
	}
}

func TestClassicListWorksWhenTheAccountCannotBeRead(t *testing.T) {
	e, f := classicEnv(t)
	f.accountErr = help.Errorf("classic-access-denied", "api.softlayer.com", 403, "/SoftLayer_Account/getObject")
	rec := get(e.h, "/classic/bare-metal-servers/list")
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	acct, _ := decode[map[string]any](t, rec)["account"].(map[string]any)
	if acct["id"] != nil || !strings.Contains(acct["note"].(string), "classic-access-denied") || strings.Contains(rec.Body.String(), clTestKey) {
		t.Fatalf("%s", rec.Body)
	}
}

func TestSourcesShowTheAccountOfEachClassicSource(t *testing.T) {
	e, f := classicEnv(t)
	f.account = classic.Account{ID: 42, CompanyName: "Alpha Ltd"}
	p := filepath.Join(t.TempDir(), "sources.yaml")
	body := "sources:\n  - {name: acct-a, kind: classic, url: 'https://api.softlayer.com/rest/v3.1'}\n  - {name: paris-vc, kind: vcenter, url: 'https://VC-Paris.example/sdk', thumbprint: AA}\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{sources.FileVar: p, sources.LoginVar("acct-a", sources.TokenPart): clTestKey,
		"V2V_SRC_PARIS_VC_USERNAME": "par", "V2V_SRC_PARIS_VC_PASSWORD": "paris-pw"}
	set, err := sources.Load(func(k string) string { return env[k] }, os.ReadFile)
	if err != nil {
		t.Fatal(err)
	}
	d := e.deps
	d.Sources = sources.NewHolder(set)
	d.Moves.Sources = d.Sources
	rec := get(New(d), "/sources")
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	for _, v := range decode[[]SourceView](t, rec) {
		switch v.Name {
		case "acct-a":
			if v.Account == nil || v.Account.ID != 42 || v.Account.Name != "Alpha Ltd" {
				t.Fatalf("%+v", v.Account)
			}
		case "paris-vc":
			if v.Account != nil {
				t.Fatalf("a vCenter source has an account: %+v", v.Account)
			}
		}
	}
	if strings.Contains(rec.Body.String(), clTestKey) {
		t.Fatal("the key is in the answer")
	}
}
