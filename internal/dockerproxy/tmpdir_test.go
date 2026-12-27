package dockerproxy_test

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"newton/internal/dockerproxy"
)

// created posts a container creation through a proxy with these options and returns what the daemon received.
func created(t *testing.T, o dockerproxy.Options, body string) string {
	t.Helper()
	d, dsock := startCg(t)
	psock := filepath.Join(shortDir(t), "p.sock")
	p, err := dockerproxy.StartWith(psock, dsock, o)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(t.Context())
	post(t, psock, "/v1.43/containers/create", body)
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.bodies) != 1 {
		t.Fatalf("%v", d.bodies)
	}
	b, _ := json.Marshal(d.bodies[0])
	return string(b)
}

// The agent's /tmp is a directory of the machine: the daemon, which has the machine's /tmp, must get its real path.
func TestTmpMountsTranslated(t *testing.T) {
	got := created(t, dockerproxy.Options{TmpDir: "/data/tmp/t7"}, `{"Image":"x","HostConfig":{"Memory":5,
		"Binds":["/tmp:/a","/tmp/x:/x:ro","/tmp/y/../z:/z","/tmpfoo:/f","volume:/v","/home/tmp:/h","/tmp/../etc:/e"],
		"Mounts":[{"Type":"bind","Source":"/tmp/m","Target":"/m","ReadOnly":true},
			{"Type":"bind","Source":"/srv","Target":"/s"},
			{"Type":"volume","Source":"tmp","Target":"/t"}]}}`)
	want := `{"HostConfig":{"Binds":["/data/tmp/t7:/a","/data/tmp/t7/x:/x:ro","/data/tmp/t7/z:/z","/tmpfoo:/f","volume:/v","/home/tmp:/h","/tmp/../etc:/e"],` +
		`"Memory":5,"Mounts":[{"ReadOnly":true,"Source":"/data/tmp/t7/m","Target":"/m","Type":"bind"},` +
		`{"Source":"/srv","Target":"/s","Type":"bind"},{"Source":"tmp","Target":"/t","Type":"volume"}]},"Image":"x"}`
	if got != want {
		t.Errorf("%s\nau lieu de\n%s", got, want)
	}
}

func TestTmpMountsUntouchedWithoutTmpDir(t *testing.T) {
	body := `{"HostConfig":{"Binds":["/tmp/x:/x"]},"Image":"x"}`
	if got := created(t, dockerproxy.Options{}, body); got != body {
		t.Error(got)
	}
}
