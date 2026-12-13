package karukan

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/adrg/xdg"
	api "github.com/dojou-dev/dojou/api/imev1"
	"github.com/dojou-dev/dojou/internal/conversion"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

func TestChildCacheHome(t *testing.T) {
	home := t.TempDir()
	binary := filepath.Join(home, "show-cache")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nprintf '%s\\n' \"$XDG_CACHE_HOME\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, env, want string }{
		{"Homebrew service", "$HOME/.cache", filepath.Join(home, ".cache")},
		{"absolute", "/custom/cache", "/custom/cache"},
		{"empty", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(xdg.Reload)
			t.Setenv("HOME", home)
			t.Setenv("XDG_CACHE_HOME", tc.env)
			xdg.Reload()
			child, err := start(binary)
			if err != nil {
				t.Fatal(err)
			}
			defer child.stop()
			if !child.output.Scan() || child.output.Text() != tc.want {
				t.Fatalf("child XDG_CACHE_HOME = %q, want %q (scan error: %v)", child.output.Text(), tc.want, child.output.Err())
			}
		})
	}
}

// A stalled child must be reaped even when the client supplied no explicit deadline.
func TestCancelDiscardsChild(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "stalled")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nexec sleep 30\n"), 0700); err != nil {
		t.Fatal(err)
	}
	child, err := start(binary)
	if err != nil {
		t.Fatal(err)
	}
	e := &engine{child: child}
	defer e.shutdown()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	timer := time.AfterFunc(50*time.Millisecond, cancel)
	defer timer.Stop()
	s := &session{engine: e}
	if err := s.call(ctx, "commit", struct{}{}, &struct{}{}); status.Code(err) != codes.Canceled {
		t.Fatalf("commit after cancellation: %v", err)
	}
	if e.child != nil || child.cmd.ProcessState == nil {
		t.Fatal("stalled child was not discarded")
	}
}

func TestKarukanConversion(t *testing.T) {
	if os.Getenv("DOJOU_TEST_KARUKAN") != "1" {
		t.Skip("set DOJOU_TEST_KARUKAN=1 to use karukan-imserver")
	}
	binary, err := Executable()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("HF_HOME", filepath.Join(home, "hf"))
	profile := filepath.Join(home, "Library", "Application Support", "com.karukan.karukan-im")
	dicts := filepath.Join(profile, "user_dicts")
	if err := os.MkdirAll(dicts, 0700); err != nil {
		t.Fatal(err)
	}
	model, err := json.Marshal(filepath.Join(home, "offline.gguf"))
	if err != nil {
		t.Fatal(err)
	}
	config := "[conversion]\nlive_conversion = false\nstrategy = \"main\"\nmodel = \"local\"\n[models]\nlocal = " + string(model) + "\n[learning]\nenabled = false\n"
	if err := os.WriteFile(filepath.Join(profile, "config.toml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	const word = "仮名変換試験"
	if err := os.WriteFile(filepath.Join(dicts, "test.tsv"), []byte("かな\t"+word+"\t名詞\t\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if r := Inspect(nil); r.Status() != "error" {
		t.Fatalf("missing local model: %v", r)
	}
	e := &engine{binary: binary}
	t.Cleanup(e.shutdown)
	server := conversion.NewServer(e)
	ctx := t.Context()
	id, err := server.Open(ctx, &emptypb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	process := e.child
	apply := func(req *api.ApplyRequest) *api.ApplyResponse {
		t.Helper()
		req.ContextId = id.Id
		out, err := server.Apply(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	for _, char := range "kana" {
		out := apply(&api.ApplyRequest{Input: &api.ApplyRequest_Key{Key: &api.KeyEvent{Key: &api.KeyEvent_Character{Character: string(char)}}}})
		if !out.Consumed || out.Display.Preedit == nil {
			t.Fatalf("composition: %v", out)
		}
	}
	out := apply(&api.ApplyRequest{Input: &api.ApplyRequest_Key{Key: &api.KeyEvent{Key: &api.KeyEvent_NamedKey{NamedKey: api.NamedKey_KEY_SPACE}}}})
	runtime := e.current(ctx, true)
	if runtime.Pid != uint32(process.cmd.Process.Pid) || !runtime.GetReady() || runtime.Version == "" || runtime.Model == "" {
		t.Fatalf("runtime during selection: %v", runtime)
	}
	if r := Inspect(runtime); r.Status() != "error" {
		t.Fatalf("runtime hid missing local model: %v", r)
	}
	items := out.Display.Candidates.GetItems()
	if len(items) == 0 || items[0].Text != word {
		t.Fatalf("candidate panel: %v", out.Display)
	}
	accept := &api.AcceptCandidate{Id: items[0].Id, Revision: out.Display.Revision}
	out = apply(&api.ApplyRequest{Input: &api.ApplyRequest_AcceptCandidate{AcceptCandidate: accept}})
	if len(out.CommittedText) != 1 || out.CommittedText[0] != word || out.Display.Preedit != nil || out.Display.Candidates != nil {
		t.Fatalf("candidate acceptance: %v", out)
	}
	// Yanagi's regular keyboard path selects with navigation and Return.
	key := func(k api.NamedKey) *api.ApplyResponse {
		return apply(&api.ApplyRequest{Input: &api.ApplyRequest_Key{Key: &api.KeyEvent{Key: &api.KeyEvent_NamedKey{NamedKey: k}}}})
	}
	for _, char := range "kana" {
		apply(&api.ApplyRequest{Input: &api.ApplyRequest_Key{Key: &api.KeyEvent{Key: &api.KeyEvent_Character{Character: string(char)}}}})
	}
	key(api.NamedKey_KEY_SPACE)
	moved := key(api.NamedKey_KEY_DOWN)
	panel := moved.Display.Candidates
	if panel == nil || panel.FocusedIndex == nil || panel.GetFocusedIndex() == 0 || int(panel.GetFocusedIndex()) >= len(panel.Items) {
		t.Fatalf("keyboard navigation: %v", panel)
	}
	selected := panel.Items[panel.GetFocusedIndex()].Text
	out = key(api.NamedKey_KEY_ENTER)
	if len(out.CommittedText) != 1 || out.CommittedText[0] != selected || out.Display.Preedit != nil {
		t.Fatalf("Return did not commit selected candidate: %v", out)
	}
	if _, err := server.Close(ctx, id); err != nil {
		t.Fatal(err)
	}
	id, err = server.Open(ctx, &emptypb.Empty{})
	if err != nil || e.child != process {
		t.Fatalf("reuse child: %v", err)
	}
	out = apply(&api.ApplyRequest{Input: &api.ApplyRequest_Commit{Commit: &emptypb.Empty{}}})
	if len(out.CommittedText) != 0 || out.Display.Preedit != nil {
		t.Fatalf("context leaked: %v", out)
	}
}

func TestLateStatusDoesNotInterruptInput(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "slow-status")
	script := `#!/bin/sh
read -r request
sleep 0.25
echo '{"jsonrpc":"2.0","id":1,"result":{"initialized":true}}'
read -r request
echo '{"jsonrpc":"2.0","id":2,"result":{"consumed":true}}'
`
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	child, err := start(binary)
	if err != nil {
		t.Fatal(err)
	}
	e := &engine{child: child}
	defer e.shutdown()
	if r := e.current(t.Context(), true); r.Ready != nil {
		t.Fatal("expected an inconclusive status")
	}
	var result struct{ Consumed bool }
	if err := child.call(t.Context(), "process_key", processKey{Keysym: 'a'}, &result); err != nil || !result.Consumed {
		t.Fatalf("input after slow probe: %v, %v", result, err)
	}
}

func TestInspectionDuringInput(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "karukan")
	script := `#!/bin/sh
i=0
while read -r request; do
 i=$((i+1))
 case "$request" in
  *status*) sleep 0.5; result='{"initialized":true,"model_name":"loaded"}' ;;
  *process_key*) result='{"consumed":true,"actions":[]}' ;;
  *) result='{}' ;;
 esac
 echo "{\"jsonrpc\":\"2.0\",\"id\":$i,\"result\":$result}"
done
`
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	child, err := start(binary)
	if err != nil {
		t.Fatal(err)
	}
	e := &engine{child: child}
	defer e.shutdown()
	s, err := e.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	runtime := e.current(t.Context(), true)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	out, err := s.Apply(ctx, &api.ApplyRequest{Input: &api.ApplyRequest_Key{Key: &api.KeyEvent{Key: &api.KeyEvent_Character{Character: "a"}}}})
	if err != nil || !out.GetConsumed() {
		t.Fatalf("input after inspection: %v", err)
	}
	if !runtime.GetReady() || runtime.Pid == 0 {
		t.Fatalf("missing runtime: %v", runtime)
	}
	if err := s.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
}
