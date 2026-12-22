package moves

import (
	"context"
	"strings"
	"testing"

	"github.com/neil1taylor/vm-2-vpc/internal/classic"
	"github.com/neil1taylor/vm-2-vpc/internal/help"
	"github.com/neil1taylor/vm-2-vpc/internal/sources"
)

// fakeClassicWithAccount lists no servers and answers one account identity per key it was connected with.
type fakeClassicWithAccount struct {
	*fakeClassic
	account classic.Account
	err     error
	calls   *int
}

func (f fakeClassicWithAccount) Account(context.Context) (classic.Account, error) {
	*f.calls++
	return f.account, f.err
}

func (f fakeClassicWithAccount) List(context.Context, classic.Kind, int) ([]classic.Summary, bool, error) {
	return nil, false, nil
}

func twoClassicSources(t *testing.T) (Deps, map[string]classic.Account, *int) {
	t.Helper()
	e := clEnv()
	delete(e, "CLASSIC_API_KEY")
	e[sources.FileVar] = "/etc/v2vd-sources.yaml"
	e[sources.LoginVar("acct-a", sources.TokenPart)] = "fake-acct-a-key"
	e[sources.LoginVar("acct-b", sources.TokenPart)] = "fake-acct-b-key"
	set := loadSetFrom(t, e, "sources:\n  - {name: acct-a, kind: classic, url: 'https://api.softlayer.com/rest/v3.1'}\n"+
		"  - {name: acct-b, kind: classic, url: 'https://api.service.softlayer.com/rest/v3.1'}\n")
	f, d := clDeps(clServer())
	accounts := map[string]classic.Account{"fake-acct-a-key": {ID: 111, CompanyName: "Alpha Ltd"}, "fake-acct-b-key": {ID: 222, CompanyName: "Beta Ltd"}}
	calls := new(int)
	d.Getenv = func(k string) string { return e[k] }
	d.Sources = sources.NewHolder(set)
	d.AccountCache = NewAccountCache()
	d.NewClassic = func(cfg classic.Config) (Classic, error) {
		return fakeClassicWithAccount{fakeClassic: f, account: accounts[cfg.APIKey], calls: calls}, nil
	}
	return d, accounts, calls
}

func TestClassicServerListNamesTheAccountOfItsSource(t *testing.T) {
	d, _, _ := twoClassicSources(t)
	for name, want := range map[string]ClassicAccountView{"acct-a": {ID: 111, Name: "Alpha Ltd"}, "acct-b": {ID: 222, Name: "Beta Ltd"}} {
		got, err := d.ClassicServers(context.Background(), name, classic.VirtualServer)
		if err != nil || got.Account != want {
			t.Fatalf("%s: %v account %+v, want %+v", name, err, got.Account, want)
		}
	}
}

func TestTheAccountOfASourceIsReadOnceAndKept(t *testing.T) {
	d, _, calls := twoClassicSources(t)
	for i := 0; i < 3; i++ {
		if got := d.ClassicAccount(context.Background(), "acct-a"); got.ID != 111 {
			t.Fatalf("%+v", got)
		}
	}
	if *calls != 1 {
		t.Fatalf("the account was read %d times", *calls)
	}
	if got := d.ClassicAccount(context.Background(), "acct-b"); got.ID != 222 || *calls != 2 {
		t.Fatalf("%+v after %d reads", got, *calls)
	}
}

func TestAnAccountThatCannotBeReadGivesANoteAndTheListStillWorks(t *testing.T) {
	d, _, _ := twoClassicSources(t)
	d.NewClassic = func(cfg classic.Config) (Classic, error) {
		return fakeClassicWithAccount{fakeClassic: &fakeClassic{}, err: help.Errorf("classic-request-failed", "api", "HTTP 500 with "+cfg.APIKey), calls: new(int)}, nil
	}
	got, err := d.ClassicServers(context.Background(), "acct-a", classic.VirtualServer)
	if err != nil || got.Account.ID != 0 || got.Account.Note == "" || strings.Contains(got.Account.Note, "fake-acct-a-key") {
		t.Fatalf("%v %+v", err, got.Account)
	}
}
