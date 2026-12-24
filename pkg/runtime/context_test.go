package runtime

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"

	"github.com/lathe-cli/lathe/pkg/config"

	"github.com/lathe-cli/lathe/internal/testutil"
)

func TestActiveContextPrecedenceAndSuccessfulSelectorPersistence(t *testing.T) {
	var requested []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requested = append(requested, r.URL.Path+"?"+r.URL.RawQuery)
		if r.URL.Path == "/pause" {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"kind\":\"paused\"}\n\n")
			return
		}
		if strings.Contains(r.URL.Path, "bad") {
			http.Error(w, "bad workspace", http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	defer srv.Close()

	config.Bind(&config.Manifest{
		CLI:      config.CLIInfo{Name: "myctl", ConfigDir: "myctl", ConfigDirEnv: "MYCTL_CONFIG_DIR", HostEnv: "MYCTL_HOST"},
		Contexts: map[string]config.ContextInfo{"workspace": {Env: "MYCTL_WORKSPACE_ID"}},
	})
	t.Setenv("MYCTL_CONFIG_DIR", t.TempDir())
	t.Setenv("MYCTL_WORKSPACE_ID", "")
	hosts, err := config.LoadHosts()
	testutil.Require(t, err == nil, "%v", err)
	hosts.Set(srv.URL, config.HostEntry{AuthType: "bearer", OAuthToken: "token", Contexts: map[string]string{"workspace": "stored"}})
	testutil.NoError(t, hosts.Save())

	list := CommandSpec{Group: "Apps", Use: "list", Method: "GET", PathTpl: "/apps", Security: &SecurityHint{Public: true}, Shortcuts: []CommandShortcut{{Use: "list-selected", Params: map[string]string{"workspace_id": "preset"}}}, Params: []ParamSpec{
		{Name: "workspace_id", Flag: "workspace-id", In: InQuery, GoType: "string", Required: true, Default: "spec-default", Context: "workspace"},
	}}
	switchWorkspace := CommandSpec{Group: "Apps", Use: "use", Method: "POST", PathTpl: "/workspaces/{workspace_id}", Security: &SecurityHint{Public: true}, Params: []ParamSpec{
		{Name: "workspace_id", Flag: "workspace-id", In: InPath, GoType: "string", Required: true},
	}, SetContext: &ContextSetHint{Name: "workspace", Param: "workspace_id"}}
	run := func(args ...string) error {
		root := newRootWithModuleGroup()
		root.SetOut(&bytes.Buffer{})
		root.SetErr(io.Discard)
		root.PersistentFlags().String("hostname", srv.URL, "")
		root.PersistentFlags().StringP("output", "o", "raw", "")
		mustBuild(t, root, "demo", []CommandSpec{list, switchWorkspace})
		root.SetArgs(args)
		return root.Execute()
	}

	testutil.NoError(t, run("demo", "apps", "list"))
	t.Setenv("MYCTL_WORKSPACE_ID", "environment")
	testutil.NoError(t, run("demo", "apps", "list"))
	testutil.NoError(t, run("demo", "apps", "list", "--workspace-id", "explicit"))
	testutil.NoError(t, run("list-selected"))
	testutil.Require(t, strings.Join(requested[:4], "|") == "/apps?workspace_id=stored|/apps?workspace_id=environment|/apps?workspace_id=explicit|/apps?workspace_id=preset", "requests = %#v", requested)
	list.Params[0].Default = ""
	t.Setenv("MYCTL_WORKSPACE_ID", "")
	testutil.NoError(t, run("demo", "apps", "list"))
	testutil.Require(t, requested[4] == "/apps?workspace_id=stored", "request = %s", requested[4])
	testutil.NoError(t, run("demo", "apps", "use", "--workspace-id", "selected"))
	if err := run("demo", "apps", "use", "--workspace-id", "bad"); err == nil {
		t.Fatal("failed selector succeeded")
	}
	reloaded, err := config.LoadHosts()
	testutil.Require(t, err == nil, "%v", err)
	entry, _ := reloaded.Get(srv.URL)
	testutil.Require(t, entry.Contexts["workspace"] == "selected" && entry.OAuthToken == "token", "entry = %+v", entry)
	pause := CommandSpec{
		Method: "POST", PathTpl: "/pause",
		Params:     []ParamSpec{{Name: "workspace_id", Flag: "workspace-id", In: InQuery, GoType: "string"}},
		SetContext: &ContextSetHint{Name: "workspace", Param: "workspace_id"},
		Output: OutputHints{Streaming: &StreamingHint{Strategy: "sse", Policy: &StreamPolicy{
			DataFormat: "json", EventNamePath: "kind", Collect: &StreamCollectHint{RequireStop: true, PauseEvents: []string{"paused"}},
		}}},
	}
	result, err := InvokeOperation(t.Context(), pause, OperationInput{Values: map[string]any{"workspace_id": "paused"}}, OperationOptions{Hostname: srv.URL, Client: ClientOptions{MaxRetries: -1}})
	testutil.Require(t, err == nil && result.Outcome == OperationOutcomePaused, "pause result = %+v, err = %v", result, err)
	reloaded, _ = config.LoadHosts()
	entry, _ = reloaded.Get(srv.URL)
	testutil.Require(t, entry.Contexts["workspace"] == "selected", "paused operation persisted context: %+v", entry.Contexts)
	t.Setenv("MYCTL_WORKSPACE_ID", "")
	testutil.NoError(t, config.MutateHosts(t.Context(), func(hosts *config.Hosts) error {
		entry, _ := hosts.Get(srv.URL)
		delete(entry.Contexts, "workspace")
		hosts.Set(srv.URL, entry)
		return nil
	}))
	if err := run("demo", "apps", "list"); err == nil || ClassifyError(err).Code != CodeUsage {
		t.Fatalf("missing context error = %v", err)
	}
}

func TestWorkflowStepUsesStoredContext(t *testing.T) {
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		_, _ = io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	config.Bind(&config.Manifest{
		CLI:      config.CLIInfo{Name: "myctl", ConfigDir: "myctl", ConfigDirEnv: "MYCTL_CONFIG_DIR", HostEnv: "MYCTL_HOST"},
		Contexts: map[string]config.ContextInfo{"workspace": {}},
	})
	t.Setenv("MYCTL_CONFIG_DIR", t.TempDir())
	hosts, _ := config.LoadHosts()
	hosts.Set(srv.URL, config.HostEntry{AuthType: "bearer", OAuthToken: "token", Contexts: map[string]string{"workspace": "ws-1"}})
	testutil.NoError(t, hosts.Save())
	root := newWorkflowRoot(io.Discard)
	testutil.NoError(t, BuildWorkflows(root, []WorkflowSpec{{Use: "check", Steps: []WorkflowStepSpec{{ID: "workspace", Operation: CommandSpec{
		Use: "get", Method: "GET", PathTpl: "/workspaces/{workspace_id}", Security: &SecurityHint{Public: true}, Params: []ParamSpec{
			{Name: "workspace_id", Flag: "workspace-id", In: InPath, GoType: "string", Required: true, Context: "workspace"},
		},
	}}}}}))
	root.SetArgs([]string{"--hostname", srv.URL, "check"})
	testutil.NoError(t, root.Execute())
	testutil.Require(t, path == "/workspaces/ws-1", "path = %q", path)
}

func TestOperationContextsWorkWhenKeyringLockedOrHeadless(t *testing.T) {
	var requested []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requested = append(requested, r.URL.Path+"?"+r.URL.RawQuery)
		_, _ = io.WriteString(w, `{}`)
	}))
	defer srv.Close()

	keyring.MockInit()
	t.Cleanup(keyring.MockInit)
	config.Bind(&config.Manifest{
		CLI:      config.CLIInfo{Name: "myctl", ConfigDir: "myctl", ConfigDirEnv: "MYCTL_CONFIG_DIR", HostEnv: "MYCTL_HOST"},
		Contexts: map[string]config.ContextInfo{"workspace": {Env: "MYCTL_WORKSPACE_ID"}},
	})
	t.Setenv("MYCTL_CONFIG_DIR", t.TempDir())
	t.Setenv("MYCTL_WORKSPACE_ID", "")
	t.Setenv("LATHE_CREDENTIAL_STORAGE", "keyring")

	hosts, err := config.LoadHosts()
	testutil.Require(t, err == nil, "LoadHosts: %v", err)
	hosts.SetCredentials(srv.URL, config.HostEntry{AuthType: "bearer", OAuthToken: "keyring-secret", Contexts: map[string]string{"workspace": "ws-initial"}})
	testutil.NoError(t, hosts.Save())

	list := CommandSpec{Group: "Apps", Use: "list", Method: "GET", PathTpl: "/apps", Security: &SecurityHint{Public: true}, Params: []ParamSpec{
		{Name: "workspace_id", Flag: "workspace-id", In: InQuery, GoType: "string", Required: true, Context: "workspace"},
	}}
	switchWorkspace := CommandSpec{Group: "Apps", Use: "use", Method: "POST", PathTpl: "/workspaces/{workspace_id}", Security: &SecurityHint{Public: true}, Params: []ParamSpec{
		{Name: "workspace_id", Flag: "workspace-id", In: InPath, GoType: "string", Required: true},
	}, SetContext: &ContextSetHint{Name: "workspace", Param: "workspace_id"}}

	run := func(args ...string) error {
		root := newRootWithModuleGroup()
		root.SetOut(&bytes.Buffer{})
		root.SetErr(io.Discard)
		root.PersistentFlags().String("hostname", srv.URL, "")
		root.PersistentFlags().StringP("output", "o", "raw", "")
		mustBuild(t, root, "demo", []CommandSpec{list, switchWorkspace})
		root.SetArgs(args)
		return root.Execute()
	}

	t.Setenv("LATHE_CREDENTIAL_STORAGE", "auto")
	t.Setenv("SSH_CONNECTION", "1")
	testutil.NoError(t, run("demo", "apps", "list"))
	testutil.Require(t, len(requested) == 1 && requested[0] == "/apps?workspace_id=ws-initial", "headless read requests = %#v", requested)
	testutil.NoError(t, run("demo", "apps", "use", "--workspace-id", "ws-headless"))

	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("LATHE_CREDENTIAL_STORAGE", "keyring")
	reloaded, err := config.LoadHosts()
	testutil.Require(t, err == nil, "LoadHosts: %v", err)
	testutil.Require(t, reloaded.CredentialStorage(srv.URL) == "keyring", "credential storage changed")
	entry, ok := reloaded.Get(srv.URL)
	testutil.Require(t, ok && entry.OAuthToken == "keyring-secret" && entry.Contexts["workspace"] == "ws-headless", "entry = %+v, ok = %t", entry, ok)

	keyring.MockInitWithError(errors.New("keyring is locked"))
	testutil.NoError(t, run("demo", "apps", "list"))
	testutil.Require(t, len(requested) == 3 && requested[2] == "/apps?workspace_id=ws-headless", "locked keyring read requests = %#v", requested)
	testutil.NoError(t, run("demo", "apps", "use", "--workspace-id", "ws-locked"))

	reloaded, err = config.LoadHosts()
	testutil.Require(t, err == nil, "LoadHosts: %v", err)
	meta, ok := reloaded.Metadata(srv.URL)
	testutil.Require(t, ok && meta.Contexts["workspace"] == "ws-locked", "meta = %+v, ok = %t", meta, ok)
	testutil.Require(t, reloaded.CredentialStorage(srv.URL) == "keyring", "credential storage lost")
}
