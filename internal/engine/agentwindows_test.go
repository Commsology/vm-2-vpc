package engine

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/neil1taylor/vm-2-vpc/internal/classic"
	"github.com/neil1taylor/vm-2-vpc/internal/guestlink"
	"github.com/neil1taylor/vm-2-vpc/internal/guestpush"
	"github.com/neil1taylor/vm-2-vpc/internal/help"
	"github.com/neil1taylor/vm-2-vpc/internal/plan"
	"github.com/neil1taylor/vm-2-vpc/internal/store"
)

const winCert = "ab12cd34ab12cd34ab12cd34ab12cd34ab12cd34ab12cd34ab12cd34ab12cd34"

type winPush struct {
	cfg      guestpush.WinRMConfig
	password string
	file     []byte
}

type winUninstall struct {
	cfg      guestpush.WinRMConfig
	password string
}

// winWorld is an agentWorld whose engine can push the Windows agent: a Windows binary, the certificate a server shows, and
// the push and uninstall over WinRM.
type winWorld struct {
	*agentWorld
	wmu         sync.Mutex
	winPushes   []winPush
	winPushErr  error
	winUninst   []winUninstall
	winUninstEr []error
	// leftover is what the look for the leftover of a removed agent finds; leftoverErr is a look that could not be made
	leftover     bool
	leftoverErr  error
	leftoverAddr []string
	leftoverCert []string
	leftoverPW   []string
}

func newWinWorld(t *testing.T) *winWorld {
	t.Helper()
	a := newAgentWorld(t)
	w := &winWorld{agentWorld: a}
	d := &a.e.d
	a.vpc.imageOS = imgWinStock
	d.GuestWindows = []byte("MZ the windows guest agent")
	d.WindowsLeftover = func(ctx context.Context, addr, cert string, password []byte) (bool, error) {
		a.log("WindowsLeftover")
		w.wmu.Lock()
		defer w.wmu.Unlock()
		w.leftoverAddr, w.leftoverPW, w.leftoverCert = append(w.leftoverAddr, addr), append(w.leftoverPW, string(password)), append(w.leftoverCert, cert)
		return w.leftover, w.leftoverErr
	}
	d.PushWindowsAgent = func(ctx context.Context, cfg guestpush.WinRMConfig, file []byte) (guestpush.Result, error) {
		a.log("PushWindowsAgent")
		w.wmu.Lock()
		defer w.wmu.Unlock()
		w.winPushes = append(w.winPushes, winPush{cfg: cfg, password: string(cfg.Password), file: append([]byte(nil), file...)})
		clear(cfg.Password)
		if w.winPushErr != nil {
			return guestpush.Result{}, w.winPushErr
		}
		return guestpush.Result{Output: "installed"}, nil
	}
	d.UninstallWindowsAgent = func(ctx context.Context, cfg guestpush.WinRMConfig) (string, error) {
		a.log("UninstallWindowsAgent")
		w.wmu.Lock()
		defer w.wmu.Unlock()
		w.winUninst = append(w.winUninst, winUninstall{cfg: cfg, password: string(cfg.Password)})
		clear(cfg.Password)
		if len(w.winUninstEr) > 0 {
			err := w.winUninstEr[0]
			w.winUninstEr = w.winUninstEr[1:]
			if err != nil {
				return "", err
			}
		}
		return "removed service v2v-guest", nil
	}
	return w
}

func windowsAgentPlan() plan.Plan {
	p := agentPlan()
	p.Guest = plan.Guest{Family: "windows", OS: "Microsoft Windows Server 2022 (64-bit)", OSSystem: "windows-server", Firmware: "bios"}
	p.Target.SSHKey, p.Target.StockImage = "winkey", imgWinName
	p.Agent.WinRMCertSHA256 = winCert
	return p
}

// runFor is a run of the move over the record, as a resumed move makes it, with the worker of the fake world.
func (w *winWorld) runFor(t *testing.T, p plan.Plan, in *store.AgentInstall) *run {
	t.Helper()
	rec := store.Record{ID: "c1", Plan: p, Agent: in}
	r := w.e.restore(context.Background(), rec, Options{ID: "c1", Log: func(s string) { w.logs = append(w.logs, s) }})
	r.wk = w.aw
	return r
}

func TestAgentSystemIsWindowsForAWindowsGuestAndLinuxForAnyOther(t *testing.T) {
	for name, tc := range map[string]struct {
		g    plan.Guest
		want string
	}{
		"windows family": {plan.Guest{Family: "windows"}, "windows"},
		"windows system": {plan.Guest{OSSystem: "windows-server"}, "windows"},
		"linux":          {plan.Guest{Family: "linux", OSSystem: "ubuntu"}, "linux"},
		"nothing known":  {plan.Guest{}, "linux"},
	} {
		p := agentPlan()
		p.Guest = tc.g
		if got := agentSystem(p); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func TestAgentFileIsBuiltFromTheBinaryOfTheGuestsSystem(t *testing.T) {
	w := newWinWorld(t)
	r := w.runFor(t, windowsAgentPlan(), nil)
	file, err := r.agentFile(windowsAgentPlan(), "WORKER-FP")
	if err != nil || !strings.HasPrefix(string(file.Data), "MZ the windows guest agent") {
		t.Fatalf("%v %q", err, file.Data)
	}
	if s, _, err := guestlink.Extract(file.Data); err != nil || s.WorkerFingerprint != "WORKER-FP" {
		t.Fatalf("%v %+v", err, s)
	}
	lin, err := r.agentFile(agentPlan(), "WORKER-FP")
	if err != nil || !strings.HasPrefix(string(lin.Data), "\x7fELF") {
		t.Fatalf("%v %q", err, lin.Data)
	}
}

func TestAgentFileOfASystemWithNoBinaryIsRefusedAndNamesTheSystem(t *testing.T) {
	w := newWinWorld(t)
	w.e.d.GuestWindows = nil
	r := w.runFor(t, windowsAgentPlan(), nil)
	_, err := r.agentFile(windowsAgentPlan(), "WORKER-FP")
	if help.CodeOf(err) != "guest-agent-not-embedded" || !strings.Contains(err.Error(), "Windows") {
		t.Fatalf("%v", err)
	}
	w.e.d.GuestWindows = []byte("not a windows executable")
	if _, err := r.agentFile(windowsAgentPlan(), "WORKER-FP"); help.CodeOf(err) != "guest-agent-not-embedded" {
		t.Fatalf("a file that does not start with MZ was used: %v", err)
	}
}

func TestWindowsAgentFileIsKeptForTheCustomerAsAWindowsFile(t *testing.T) {
	w := newWinWorld(t)
	p := windowsAgentPlan()
	r := w.runFor(t, p, nil)
	if err := r.keepAgentFile(p, []byte("MZ per-move file")); err != nil {
		t.Fatal(err)
	}
	dl, err := w.files.AgentFile("c1")
	if err != nil || dl.Name != guestpush.WindowsAgentName || dl.Install != guestpush.CustomerInstallWindows || string(dl.Data) != "MZ per-move file" {
		t.Fatalf("%v %+v", err, dl)
	}
	if !r.agentFileKept {
		t.Fatal("the run does not know it holds the file")
	}
}

func TestWindowsPushLogsInWithTheFingerprintInThePlanPinned(t *testing.T) {
	w := newWinWorld(t)
	w.api.password = "Adm1n-Secret-PW"
	p := windowsAgentPlan()
	r := w.runFor(t, p, nil)
	if err := r.pushAgentToClassic(p, w.aw, []byte("MZ file"), false); err != nil {
		t.Fatal(err)
	}
	if len(w.winPushes) != 1 || w.count("PushAgent") != 0 {
		t.Fatalf("pushes %d, ssh pushes %d", len(w.winPushes), w.count("PushAgent"))
	}
	got := w.winPushes[0]
	if got.cfg.Addr != "10.118.0.10:5986" || got.cfg.Username != "Administrator" || got.cfg.CertSHA256 != winCert ||
		got.password != "Adm1n-Secret-PW" || string(got.file) != "MZ file" {
		t.Fatalf("push %+v", got)
	}
	mustBefore(t, w.world, "ClassicRootPassword", "PushWindowsAgent")
	in := r.agentInstall()
	if in == nil || !in.Installed || in.CertSHA256 != winCert || in.HostKey != "" {
		t.Fatalf("record %+v", in)
	}
	// the dial the login uses is the worker's, for tcp only
	if got.cfg.Dial == nil {
		t.Fatal("the login is not made through the worker")
	}
	if _, err := got.cfg.Dial("udp", "10.118.0.10:5986"); err == nil {
		t.Fatal("a non-tcp connection was dialled")
	}
}

func TestWindowsPushNeverShowsThePasswordInTheRecordOrTheLog(t *testing.T) {
	w := newWinWorld(t)
	w.api.password = "Adm1n-Secret-PW"
	w.winPushErr = help.Errorf("agent-push-failed", "10.118.0.10:5986", "boom "+w.api.password)
	p := windowsAgentPlan()
	r := w.runFor(t, p, nil)
	_ = r.pushAgentToClassic(p, w.aw, []byte("MZ file"), false)
	r.logf("failed: %v", w.winPushErr)
	r.warn(help.New("agent-push-failed", "x", w.api.password))
	all := strings.Join(append(append([]string(nil), w.logs...), r.rec.Warnings...), "\n")
	if strings.Contains(all, "Adm1n-Secret-PW") {
		t.Fatalf("the password is shown: %s", all)
	}
}

func TestWindowsPushRefusedLoginIsAWarningThatNamesTheCustomerInstall(t *testing.T) {
	w := newWinWorld(t)
	p := windowsAgentPlan()
	w.winPushErr = help.Errorf("agent-login-refused", "10.118.0.10:5986", "Administrator", guestpush.CustomerInstallWindows)
	r := w.runFor(t, p, nil)
	if err := r.pushAgentToClassic(p, w.aw, []byte("MZ file"), false); err != nil {
		t.Fatalf("a refused password ends the move: %v", err)
	}
	if len(r.rec.Warnings) != 1 || !strings.Contains(r.rec.Warnings[0], "v2v-guest.exe install") {
		t.Fatalf("warnings %v", r.rec.Warnings)
	}
	if in := r.agentInstall(); in != nil && in.Installed {
		t.Fatalf("record %+v", in)
	}
}

func TestWindowsRehashPushKeepsTheCertificateTheFirstLoginRecorded(t *testing.T) {
	w := newWinWorld(t)
	p := windowsAgentPlan()
	recorded := strings.Repeat("0f", 32)
	r := w.runFor(t, p, &store.AgentInstall{Installed: true, CertSHA256: recorded})
	if err := r.pushAgentToClassic(p, w.aw, []byte("MZ file"), true); err != nil {
		t.Fatal(err)
	}
	if len(w.winPushes) != 1 || w.winPushes[0].cfg.CertSHA256 != recorded {
		t.Fatalf("pushes %+v", w.winPushes)
	}
}

func TestWindowsAgentIsTakenOffWithTheRecordedCertificatePinned(t *testing.T) {
	w := newWinWorld(t)
	w.api.password = "Adm1n-Secret-PW"
	p := windowsAgentPlan()
	r := w.runFor(t, p, &store.AgentInstall{Installed: true, CertSHA256: winCert})
	r.uninstallAgent(context.Background(), w.aw, p, "10.118.0.10:5986", store.AgentInstall{Installed: true, CertSHA256: winCert})
	if len(w.winUninst) != 1 || w.count("UninstallAgent") != 0 {
		t.Fatalf("uninstalls %d, ssh uninstalls %d", len(w.winUninst), w.count("UninstallAgent"))
	}
	u := w.winUninst[0]
	if u.cfg.Addr != "10.118.0.10:5986" || u.cfg.Username != "Administrator" || u.cfg.CertSHA256 != winCert || u.password != "Adm1n-Secret-PW" {
		t.Fatalf("uninstall %+v", u)
	}
	if len(r.rec.Notes) != 1 || !strings.Contains(r.rec.Notes[0], "removed service v2v-guest") {
		t.Fatalf("notes %v", r.rec.Notes)
	}
}

func TestWindowsAgentThatCannotBeTakenOffNamesTheCustomersUninstall(t *testing.T) {
	w := newWinWorld(t)
	p := windowsAgentPlan()
	r := w.runFor(t, p, &store.AgentInstall{Installed: true, CertSHA256: winCert})
	for i := 0; i < 50; i++ {
		w.winUninstEr = append(w.winUninstEr, errors.New("the server does not answer"))
	}
	w.e.d.Timeouts.Unreachable, w.e.d.Timeouts.Poll = 3*time.Second, time.Second
	r.uninstallAgent(context.Background(), w.aw, p, "10.118.0.10:5986", store.AgentInstall{Installed: true, CertSHA256: winCert})
	if len(r.rec.Warnings) != 1 || !strings.Contains(r.rec.Warnings[0], "v2v-guest.exe uninstall") || strings.Contains(r.rec.Warnings[0], "sudo") {
		t.Fatalf("warnings %v", r.rec.Warnings)
	}
}

func TestDropAgentOfAStoppedWindowsSourceNamesTheWindowsUninstall(t *testing.T) {
	w := newWinWorld(t)
	p := windowsAgentPlan()
	r := w.runFor(t, p, &store.AgentInstall{Installed: true, CertSHA256: winCert})
	r.agentSourceOff = true
	r.dropAgent()
	if len(r.rec.Notes) != 1 || !strings.Contains(r.rec.Notes[0], "v2v-guest.exe uninstall") || strings.Contains(r.rec.Notes[0], "sudo") {
		t.Fatalf("notes %v", r.rec.Notes)
	}
	if len(w.winUninst) != 0 {
		t.Fatal("a stopped server was logged in to")
	}
}

func TestDropAgentOfACustomerInstalledWindowsAgentNamesTheWindowsUninstall(t *testing.T) {
	w := newWinWorld(t)
	p := windowsAgentPlan()
	r := w.runFor(t, p, nil)
	r.agentDialled = true
	r.dropAgent()
	if len(r.rec.Warnings) != 1 || !strings.Contains(r.rec.Warnings[0], "v2v-guest.exe uninstall") {
		t.Fatalf("warnings %v", r.rec.Warnings)
	}
}

func TestWindowsAgentMoveRunsEveryStepThroughWinRMAndTheWindowsFix(t *testing.T) {
	w := newWinWorld(t)
	w.api.password = "Adm1n-Secret-PW"
	w.switchoverAfter(t, 1)
	rec, err := w.run(t, windowsAgentPlan())
	if err != nil || rec.Outcome.Status != store.StatusSucceeded {
		t.Fatalf("move: %v %+v\ncalls: %v", err, rec.Outcome, w.calls)
	}
	if got := strings.Join(stepNames(rec), " "); got != strings.Join(agentSteps14, " ") {
		t.Fatalf("steps %s", got)
	}
	for _, order := range [][2]string{{"AllowAgent", "PushWindowsAgent"},
		{"PushWindowsAgent", "WaitAgent"}, {"WaitAgent", "AgentStart:first-copy"}, {"AgentStart:compare", "CutoverStop"}, {"CutoverStop", "ClassicPowerOff"},
		{"StopAgentReceiver", "StartInPlace"}, {"StartInPlace", "FixWindowsGuest"}, {"FixWindowsGuest", "CreateTarget"}} {
		mustBefore(t, w.world, order[0], order[1])
	}
	for _, call := range []string{"PushAgent", "UninstallAgent", "UninstallWindowsAgent", "FixGuest", "ClassicStartRescue", "ClassicPowerOn"} {
		if w.count(call) != 0 {
			t.Errorf("%s was called: %v", call, w.calls)
		}
	}
	if len(w.winPushes) != 1 || w.winPushes[0].cfg.Addr != "10.118.0.10:5986" || !strings.HasPrefix(string(w.winPushes[0].file), "MZ the windows guest agent") {
		t.Fatalf("pushes %+v", w.winPushes)
	}
	w.agentFileGone(t)
	// the stopped server cannot be reached to remove the agent: the record names the Windows command
	found := false
	for _, n := range rec.Notes {
		found = found || (strings.Contains(n, "stopped after the final pass") && strings.Contains(n, "v2v-guest.exe uninstall") && !strings.Contains(n, "sudo"))
	}
	if !found {
		t.Fatalf("notes %v", rec.Notes)
	}
	text := strings.Join(append(append(append([]string(nil), w.logs...), rec.Notes...), rec.Warnings...), "\n")
	if strings.Contains(text, "Adm1n-Secret-PW") {
		t.Fatal("the password is in the log or the record")
	}
	if rec.Agent == nil || rec.Agent.CertSHA256 != winCert {
		t.Fatalf("record %+v", rec.Agent)
	}
}

func TestWindowsAgentMoveWithoutTheWindowsAgentIsRefusedAtStepOneAndLinuxIsNot(t *testing.T) {
	w := newWinWorld(t)
	w.e.d.GuestWindows = nil
	rec, err := w.run(t, windowsAgentPlan())
	if help.CodeOf(err) != "guest-agent-not-embedded" || rec.Outcome.FailedStep != "1-plan-check" || w.count("CreateWorker") != 0 {
		t.Fatalf("%v %+v", err, rec.Outcome)
	}
	// a Linux move needs no Windows agent
	b := newAgentWorld(t)
	b.switchoverAfter(t, 1)
	if rec, err := b.run(t, agentPlan()); err != nil || rec.Outcome.Status != store.StatusSucceeded {
		t.Fatalf("%v %+v", err, rec.Outcome)
	}
	// and a Windows move needs no Linux agent
	w2 := newWinWorld(t)
	w2.e.d.GuestLinux = nil
	w2.switchoverAfter(t, 1)
	if rec, err := w2.run(t, windowsAgentPlan()); err != nil || rec.Outcome.Status != store.StatusSucceeded {
		t.Fatalf("%v %+v", err, rec.Outcome)
	}
}

func TestWindowsAgentMoveIsRefusedForABareMetalSourceAndForABareMetalTarget(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*plan.Plan)
		code string
	}{
		"bare metal source": {func(p *plan.Plan) { p.Kind = plan.SourceClassicBM }, "plan-agent-windows-not-built"},
		"bare metal target": {func(p *plan.Plan) { p.Target.Kind = plan.TargetBareMetal }, "plan-agent-bare-metal-target"},
	} {
		w := newWinWorld(t)
		p := windowsAgentPlan()
		tc.edit(&p)
		rec, err := w.run(t, p)
		if !refusedWith(err, tc.code) || w.count("CreateWorker") != 0 {
			t.Errorf("%s: %v %+v", name, err, rec.Outcome)
		}
	}
}

func TestWindowsAgentMoveOfAServerWithABitLockerVolumeIsRefusedBeforeAByteIsCopied(t *testing.T) {
	w := newWinWorld(t)
	w.aw.system = &guestlink.SystemFacts{BitLocker: []guestlink.BitLockerVolume{{Letter: "E:", State: guestlink.BitLockerOn}}}
	rec, err := w.run(t, windowsAgentPlan())
	if !refusedWith(err, "agent-bitlocker-on") || rec.Outcome.FailedStep != "6-agent-first-copy" || len(w.aw.commands) != 0 {
		t.Fatalf("%v %+v commands %v", err, rec.Outcome, w.aw.commands)
	}
	if strings.Contains(err.Error(), "10.118") {
		t.Fatalf("the refusal shows an address: %v", err)
	}
	// the server was never stopped, and the agent comes off it over WinRM with the pinned certificate
	if w.api.state() != classic.PowerOn || len(w.winUninst) != 1 || w.winUninst[0].cfg.CertSHA256 != winCert || w.count("UninstallAgent") != 0 {
		t.Fatalf("power %v uninstalls %+v", w.api.state(), w.winUninst)
	}
	w.agentFileGone(t)
}

func TestWindowsAgentMoveOfAVolumeWithTooLittleRoomForShadowCopiesIsRefused(t *testing.T) {
	w := newWinWorld(t)
	w.aw.system = &guestlink.SystemFacts{Volumes: []guestlink.VolumeSpace{{Letter: "C:", SizeBytes: 100 << 30, FreeBytes: 1 << 30}}}
	_, err := w.run(t, windowsAgentPlan())
	if !refusedWith(err, "agent-vss-space") || len(w.aw.commands) != 0 {
		t.Fatalf("%v", err)
	}
}

func TestWindowsAgentStopThatFailsFallsBackAndTheAgentComesOffTheServerThatStartsAgain(t *testing.T) {
	w := newWinWorld(t)
	w.switchoverAfter(t, 1)
	w.cut.stopErr = errors.New("the final pass failed")
	rec, err := w.run(t, windowsAgentPlan())
	if err == nil || rec.Outcome.Status != store.StatusFellBack || rec.Outcome.FailedStep != "9-final-pass-requested" {
		t.Fatalf("%v %+v", err, rec.Outcome)
	}
	mustBefore(t, w.world, "CutoverRelease", "ClassicPowerOn")
	mustBefore(t, w.world, "ClassicPowerOn", "UninstallWindowsAgent")
	if w.api.state() != classic.PowerOn || len(w.winUninst) != 1 || w.winUninst[0].cfg.CertSHA256 != winCert || w.count("UninstallAgent") != 0 {
		t.Fatalf("power %v uninstalls %+v", w.api.state(), w.winUninst)
	}
	w.agentFileGone(t)
}

func TestWindowsAgentWorkerLostIsReplacedAndTheNewPushKeepsThePinnedCertificate(t *testing.T) {
	w := newWinWorld(t)
	w.loseWorker(t, 1)
	rec, err := w.run(t, windowsAgentPlan())
	if err != nil || rec.Outcome.Status != store.StatusSucceeded {
		t.Fatalf("move: %v %+v\ncalls: %v", err, rec.Outcome, w.calls)
	}
	if len(w.winPushes) != 2 || w.winPushes[1].cfg.CertSHA256 != winCert || w.count("PushAgent") != 0 {
		t.Fatalf("pushes %d", len(w.winPushes))
	}
}

// refusedWith is whether err is, or holds, the refusal with the code.
func refusedWith(err error, code string) bool {
	if help.CodeOf(err) == code {
		return true
	}
	var rs help.Refusals
	if errors.As(err, &rs) {
		for _, r := range rs {
			if r.Code == code {
				return true
			}
		}
	}
	return false
}

func TestWindowsAgentFallBackAfterTheWorkerIsDeletedTakesTheAgentOffWithoutTheWorker(t *testing.T) {
	w := newWinWorld(t)
	w.switchoverAfter(t, 1)
	w.world.probeErr = errors.New("no answer")
	rec, err := w.run(t, windowsAgentPlan())
	if err == nil || rec.Outcome.Status != store.StatusFellBack || rec.Outcome.FailedStep != "13-confirm" {
		t.Fatalf("%v %+v", err, rec.Outcome)
	}
	if len(w.winUninst) != 1 || w.winUninst[0].cfg.Dial != nil {
		t.Fatalf("uninstalls %+v: the login must not go through the deleted worker", w.winUninst)
	}
}

func TestWindowsFirstPushPinsTheFingerprintTheCustomerGaveAndRecordsItInLowerCase(t *testing.T) {
	w := newWinWorld(t)
	w.api.password = "Adm1n-Secret-PW"
	p := windowsAgentPlan()
	p.Agent.WinRMCertSHA256 = strings.ToUpper(winCert)
	r := w.runFor(t, p, nil)
	if err := r.pushAgentToClassic(p, w.aw, []byte("MZ file"), false); err != nil {
		t.Fatal(err)
	}
	if len(w.winPushes) != 1 || w.winPushes[0].cfg.CertSHA256 != winCert {
		t.Fatalf("pushes %+v", w.winPushes)
	}
	if in := r.agentInstall(); in == nil || in.CertSHA256 != winCert {
		t.Fatalf("record %+v", in)
	}
}

func TestWindowsFirstPushWithNoFingerprintInThePlanSendsNoPassword(t *testing.T) {
	w := newWinWorld(t)
	w.api.password = "Adm1n-Secret-PW"
	p := windowsAgentPlan()
	p.Agent.WinRMCertSHA256 = ""
	r := w.runFor(t, p, nil)
	err := r.pushAgentToClassic(p, w.aw, []byte("MZ file"), false)
	if help.CodeOf(err) != "agent-windows-cert-needed" || w.count("ClassicRootPassword") != 0 || len(w.winPushes) != 0 {
		t.Fatalf("%v; password reads %d, pushes %d", err, w.count("ClassicRootPassword"), len(w.winPushes))
	}
}

// dialsTo is a worker whose connections all end at one address, the impostor's.
type dialsTo struct {
	*fakeAgentWorker
	to string
}

func (d dialsTo) DialThrough(ctx context.Context, _ string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "tcp", d.to)
}

func TestWindowsPushToAServerShowingAnotherCertificateThanTheOneGivenSendsNoPassword(t *testing.T) {
	w := newWinWorld(t)
	w.api.password = "Adm1n-Secret-PW"
	var seen atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { seen.Add(1) }))
	defer srv.Close()
	w.e.d.PushWindowsAgent = guestpush.PushWindows
	aw := dialsTo{w.aw, srv.Listener.Addr().String()}
	p := windowsAgentPlan()
	p.Agent.WinRMCertSHA256 = winCert
	r := w.runFor(t, p, nil)
	err := r.pushAgentToClassic(p, aw, []byte("MZ file"), false)
	if err == nil || seen.Load() != 0 {
		t.Fatalf("%v; requests the impostor received: %d", err, seen.Load())
	}
}

func TestWindowsAgentMoveWithNoFingerprintInThePlanIsRefusedAtStepOneBeforeAnythingIsBuilt(t *testing.T) {
	w := newWinWorld(t)
	p := windowsAgentPlan()
	p.Agent.WinRMCertSHA256 = ""
	rec, err := w.run(t, p)
	if help.CodeOf(err) != "agent-windows-cert-needed" || rec.Outcome.FailedStep != "1-plan-check" || w.count("CreateWorker") != 0 || w.count("ClassicRootPassword") != 0 {
		t.Fatalf("%v %+v", err, rec.Outcome)
	}
	if !strings.Contains(err.Error(), "WSMan:") {
		t.Fatalf("the refusal does not say how to read the fingerprint: %v", err)
	}
}

// A server that holds the leftover of a removed agent is refused at step 1, before the worker, its key, its address or any volume
// is made, with the message to restart the server (#917).
func TestWindowsMoveIsRefusedAtStepOneForTheLeftoverOfARemovedAgent(t *testing.T) {
	w := newWinWorld(t)
	w.api.password = "Adm1n-Secret-PW"
	w.leftover = true
	rec, err := w.run(t, windowsAgentPlan())
	if help.CodeOf(err) != "agent-leftover-needs-restart" || rec.Outcome.FailedStep != stepPlan {
		t.Fatalf("err %v outcome %+v", err, rec.Outcome)
	}
	if !strings.Contains(err.Error(), "restart the server") {
		t.Fatalf("the message does not say to restart: %v", err)
	}
	for _, call := range []string{"CreateKey", "CreateWorker", "ReserveIP", "CreateTarget", "CreateStockInstance", "PushWindowsAgent"} {
		if w.count(call) != 0 {
			t.Errorf("%s was called after a refusal at step 1: %v", call, w.calls)
		}
	}
	if len(w.leftoverAddr) != 1 || w.leftoverAddr[0] != "10.118.0.10:5986" || w.leftoverPW[0] != "Adm1n-Secret-PW" || w.leftoverCert[0] != winCert {
		t.Fatalf("the look was made at %v", w.leftoverAddr)
	}
}

// A look that cannot be made (the control process may not reach the server's WinRM port: the move's worker does) never refuses a
// move; step 5 checks as before.
func TestWindowsMoveGoesOnWhenTheLeftoverLookCannotBeMade(t *testing.T) {
	w := newWinWorld(t)
	w.leftoverErr = errors.New("nothing answered")
	w.leftover = true
	w.switchoverAfter(t, 1)
	rec, err := w.run(t, windowsAgentPlan())
	if err != nil || rec.Outcome.Status != store.StatusSucceeded {
		t.Fatalf("move: %v %+v", err, rec.Outcome)
	}
}

func TestWindowsMoveWithNoLeftoverIsLookedAtOnceAndGoesOn(t *testing.T) {
	w := newWinWorld(t)
	w.switchoverAfter(t, 1)
	rec, err := w.run(t, windowsAgentPlan())
	if err != nil || rec.Outcome.Status != store.StatusSucceeded || w.count("WindowsLeftover") != 1 {
		t.Fatalf("move: %v %+v looks %d", err, rec.Outcome, w.count("WindowsLeftover"))
	}
}

// A fingerprint in the plan that is not the one the server shows is refused at step 1, before the worker, its key, its address or
// any volume is made, with the command that prints the right one (#930). The look at step 1 reads the certificate in the TLS
// handshake and sends no password to a certificate that is not the pinned one; the guestpush tests prove that.
func TestWindowsMoveWithAWrongFingerprintIsRefusedAtStepOneBeforeAnythingIsMade(t *testing.T) {
	w := newWinWorld(t)
	w.api.password = "Adm1n-Secret-PW"
	w.leftoverErr = help.Errorf("agent-certificate-mismatch", "10.118.0.10:5986")
	rec, err := w.run(t, windowsAgentPlan())
	if help.CodeOf(err) != "agent-windows-cert-wrong" || rec.Outcome.FailedStep != stepPlan {
		t.Fatalf("err %v outcome %+v", err, rec.Outcome)
	}
	for _, want := range []string{"10.118.0.10:5986", "agent.winrmCertSHA256", "WSMan:", "not the one"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "Adm1n-Secret-PW") {
		t.Fatalf("the refusal holds the password: %v", err)
	}
	for _, call := range []string{"CreateKey", "CreateWorker", "ReserveIP", "CreateTarget", "CreateStockInstance", "PushWindowsAgent"} {
		if w.count(call) != 0 {
			t.Errorf("%s was called after a refusal at step 1: %v", call, w.calls)
		}
	}
}
