package dockerproxy_test

import (
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"sync"
	"testing"

	"newton/internal/dockerproxy"
)

// cgDaemon note ce que le démon reçoit : corps de création des conteneurs et paramètres de build.
type cgDaemon struct {
	mu      sync.Mutex
	bodies  []map[string]any
	builds  []url.Values
	driver  string
	version string
}

func (d *cgDaemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case r.URL.Path == "/info":
		json.NewEncoder(w).Encode(map[string]string{"CgroupDriver": d.driver, "CgroupVersion": d.version})
	case r.Method == "POST" && (r.URL.Path == "/containers/create" || r.URL.Path == "/v1.43/containers/create"):
		var b map[string]any
		json.NewDecoder(r.Body).Decode(&b)
		d.bodies = append(d.bodies, b)
		w.WriteHeader(201)
		w.Write([]byte(`{"Id":"c1"}`))
	case r.Method == "POST" && (r.URL.Path == "/build" || r.URL.Path == "/v1.43/build"):
		d.builds = append(d.builds, r.URL.Query())
		w.Write([]byte("{}"))
	default:
		w.WriteHeader(404)
	}
}

func startCg(t *testing.T) (*cgDaemon, string) {
	t.Helper()
	sock := filepath.Join(shortDir(t), "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	d := &cgDaemon{driver: "systemd", version: "2"}
	srv := &http.Server{Handler: d}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return d, sock
}

// Le conteneur créé est rangé dans la slice de l'exécution, même si l'agent a demandé un autre groupe parent ;
// le reste de sa configuration est conservé.
func TestCgroupParentImposedOnContainers(t *testing.T) {
	d, dsock := startCg(t)
	psock := filepath.Join(shortDir(t), "p.sock")
	p, err := dockerproxy.StartWith(psock, dsock, dockerproxy.Options{Labels: labels, CgroupParent: "newton-ab-r1.slice"})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(t.Context())
	post(t, psock, "/containers/create", `{"Image":"x"}`)
	post(t, psock, "/v1.43/containers/create", `{"Image":"y","HostConfig":{"CgroupParent":"system.slice","Memory":1048576}}`)
	post(t, psock, "/containers/create", `{"Image":"z","HostConfig":null}`)
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.bodies) != 3 {
		t.Fatalf("%v", d.bodies)
	}
	for i, b := range d.bodies {
		hc, _ := b["HostConfig"].(map[string]any)
		if hc["CgroupParent"] != "newton-ab-r1.slice" {
			t.Fatalf("corps %d : %v", i, b)
		}
	}
	if hc := d.bodies[1]["HostConfig"].(map[string]any); hc["Memory"] != float64(1048576) {
		t.Fatalf("réglage de l'agent perdu : %v", hc)
	}
}

// Sans groupe parent demandé, le corps ne reçoit pas de HostConfig ajouté.
func TestNoCgroupParentLeavesBodyAlone(t *testing.T) {
	d, dsock := startCg(t)
	psock := filepath.Join(shortDir(t), "p.sock")
	p, _ := dockerproxy.StartWith(psock, dsock, dockerproxy.Options{Labels: labels})
	defer p.Close(t.Context())
	post(t, psock, "/containers/create", `{"Image":"x"}`)
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.bodies[0]["HostConfig"]; ok {
		t.Fatalf("%v", d.bodies[0])
	}
}

// Une construction d'image est faite dans la slice aussi (paramètre cgroupparent), quoi que demande l'agent.
func TestCgroupParentOnBuild(t *testing.T) {
	d, dsock := startCg(t)
	psock := filepath.Join(shortDir(t), "p.sock")
	p, _ := dockerproxy.StartWith(psock, dsock, dockerproxy.Options{Labels: labels, CgroupParent: "newton-ab-r1.slice"})
	defer p.Close(t.Context())
	post(t, psock, "/build?t=x", ``)
	post(t, psock, "/v1.43/build?cgroupparent=system.slice", ``)
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.builds) != 2 {
		t.Fatalf("%v", d.builds)
	}
	for _, q := range d.builds {
		if got := q["cgroupparent"]; len(got) != 1 || got[0] != "newton-ab-r1.slice" {
			t.Fatalf("%v", q)
		}
	}
	if d.builds[0].Get("t") != "x" {
		t.Fatalf("paramètre de l'agent perdu : %v", d.builds[0])
	}
}

func TestInfo(t *testing.T) {
	d, dsock := startCg(t)
	drv, ver, err := dockerproxy.Info(dsock)
	if err != nil || drv != "systemd" || ver != "2" {
		t.Fatal(drv, ver, err)
	}
	d.mu.Lock()
	d.driver, d.version = "cgroupfs", "1"
	d.mu.Unlock()
	if drv, ver, _ := dockerproxy.Info(dsock); drv != "cgroupfs" || ver != "1" {
		t.Fatal(drv, ver)
	}
	if _, _, err := dockerproxy.Info(filepath.Join(shortDir(t), "absent.sock")); err == nil {
		t.Fatal("erreur attendue sans démon")
	}
}
