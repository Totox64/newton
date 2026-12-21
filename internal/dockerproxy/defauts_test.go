package dockerproxy_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"newton/internal/dockerproxy"
)

type res struct {
	kind, id string
	labels   map[string]string
}

// labDaemon est un faux démon qui mémorise les étiquettes, se liste par filtre et supprime.
type labDaemon struct {
	mu        sync.Mutex
	res       []res
	deleted   []string
	createLag time.Duration            // durée d'une création de conteneur nommé « lent »
	slowDel   map[string]time.Duration // suppression qui traîne, par identifiant
	failDel   map[string]bool
	next      int
}

func (d *labDaemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if i := strings.Index(path[1:], "/"); strings.HasPrefix(path, "/v1.") && i > 0 {
		path = path[i+1:]
	}
	switch {
	case r.Method == "POST" && strings.HasSuffix(path, "/create"):
		kind := strings.Split(path, "/")[1]
		var body struct {
			Labels map[string]string
			Name   string
		}
		json.NewDecoder(r.Body).Decode(&body)
		if body.Name == "lent" {
			time.Sleep(d.createLag)
		}
		d.mu.Lock()
		d.next++
		id := fmt.Sprintf("id%d", d.next)
		if body.Name != "" {
			id = body.Name
		}
		d.res = append(d.res, res{kind, id, body.Labels})
		d.mu.Unlock()
		w.WriteHeader(201)
		if kind == "volumes" {
			fmt.Fprintf(w, `{"Name":%q}`, id)
		} else {
			fmt.Fprintf(w, `{"Id":%q}`, id)
		}
	case r.Method == "GET" && (path == "/containers/json" || path == "/networks" || path == "/volumes"):
		kind := strings.Split(path, "/")[1]
		var f struct{ Label []string }
		json.Unmarshal([]byte(r.URL.Query().Get("filters")), &f)
		d.mu.Lock()
		defer d.mu.Unlock()
		var out []map[string]any
		for _, x := range d.res {
			if x.kind != kind {
				continue
			}
			k, v, _ := strings.Cut(f.Label[0], "=")
			if x.labels[k] != v {
				continue
			}
			e := map[string]any{"Labels": x.labels}
			if kind == "volumes" {
				e["Name"] = x.id
			} else {
				e["Id"] = x.id
			}
			out = append(out, e)
		}
		if kind == "volumes" {
			json.NewEncoder(w).Encode(map[string]any{"Volumes": out})
		} else {
			json.NewEncoder(w).Encode(out)
		}
	case r.Method == "DELETE":
		id := path[strings.LastIndex(path, "/")+1:]
		d.mu.Lock()
		lag, fail := d.slowDel[id], d.failDel[id]
		d.mu.Unlock()
		time.Sleep(lag)
		d.mu.Lock()
		defer d.mu.Unlock()
		if fail {
			w.WriteHeader(500)
			return
		}
		d.deleted = append(d.deleted, path)
		d.res = slices.DeleteFunc(d.res, func(x res) bool { return x.id == id })
		w.WriteHeader(204)
	default:
		w.WriteHeader(404)
	}
}

func (d *labDaemon) deletedList() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.deleted)
}

func startLab(t *testing.T) (*labDaemon, string) {
	t.Helper()
	sock := filepath.Join(shortDir(t), "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	d := &labDaemon{}
	srv := &http.Server{Handler: d}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return d, sock
}

func post(t *testing.T, sock, path, body string) *http.Response {
	t.Helper()
	r, err := client(sock).Post("http://docker"+path, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	return r
}

var labels = map[string]string{dockerproxy.LabelData: "/data", dockerproxy.LabelRun: "inst-7"}

func TestCreationsGetLabelsAndKeepOwn(t *testing.T) {
	d, dsock := startLab(t)
	psock := filepath.Join(shortDir(t), "p.sock")
	p, _ := dockerproxy.StartLabeled(psock, dsock, labels)
	post(t, psock, "/v1.43/containers/create", `{"Image":"x"}`)
	post(t, psock, "/networks/create", `{"Name":"net"}`)
	post(t, psock, "/containers/create", `{"Image":"y","Labels":{"a":"b"}}`)
	d.mu.Lock()
	got := slices.Clone(d.res)
	d.mu.Unlock()
	if len(got) != 3 {
		t.Fatalf("%+v", got)
	}
	for _, x := range got {
		if x.labels[dockerproxy.LabelRun] != "inst-7" || x.labels[dockerproxy.LabelData] != "/data" {
			t.Errorf("étiquettes absentes : %+v", x)
		}
	}
	if got[2].labels["a"] != "b" {
		t.Errorf("étiquette de l'agent perdue : %+v", got[2])
	}
	p.Close(context.Background())
}

func TestVolumesAreDeleted(t *testing.T) {
	d, dsock := startLab(t)
	for _, path := range []string{"/v1.43/volumes/create", "/volumes/create"} {
		psock := filepath.Join(shortDir(t), "p.sock")
		p, _ := dockerproxy.StartLabeled(psock, dsock, labels)
		post(t, psock, path, `{"Name":"donnees"}`)
		if err := p.Close(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := d.deletedList(); !slices.Contains(got, "/volumes/donnees") {
			t.Fatalf("%s : %q", path, got)
		}
		d.mu.Lock()
		d.deleted = nil
		d.mu.Unlock()
	}
}

func TestCloseDeletesCreationInFlight(t *testing.T) {
	d, dsock := startLab(t)
	d.createLag = 300 * time.Millisecond
	psock := filepath.Join(shortDir(t), "p.sock")
	p, _ := dockerproxy.StartLabeled(psock, dsock, labels)
	go func() {
		client(psock).Post("http://docker/containers/create", "application/json", strings.NewReader(`{"Name":"lent"}`))
	}()
	time.Sleep(50 * time.Millisecond)
	if err := p.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := d.deletedList(); !slices.Contains(got, "/containers/lent") {
		t.Fatalf("conteneur en cours de création non supprimé : %q", got)
	}
}

func TestCloseSlowOrFailingDeleteDoesNotStopOthers(t *testing.T) {
	defer dockerproxy.SetRequestTimeoutForTest(150 * time.Millisecond)()
	d, dsock := startLab(t)
	d.slowDel = map[string]time.Duration{"a": time.Second}
	d.failDel = map[string]bool{"b": true}
	psock := filepath.Join(shortDir(t), "p.sock")
	p, _ := dockerproxy.StartLabeled(psock, dsock, labels)
	for _, n := range []string{"a", "b", "c"} {
		post(t, psock, "/containers/create", `{"Name":"`+n+`"}`)
	}
	start := time.Now()
	if err := p.Close(context.Background()); err == nil {
		t.Error("erreurs attendues")
	}
	if got := d.deletedList(); !slices.Contains(got, "/containers/c") {
		t.Fatalf("%q", got)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("trop lent")
	}
}

func TestCloseMissingDaemonIsFast(t *testing.T) {
	psock := filepath.Join(shortDir(t), "p.sock")
	p, _ := dockerproxy.StartLabeled(psock, filepath.Join(shortDir(t), "absent.sock"), labels)
	start := time.Now()
	p.Close(context.Background())
	if time.Since(start) > time.Second {
		t.Fatal("Close lent sans démon")
	}
}

func TestSweep(t *testing.T) {
	d, dsock := startLab(t)
	mk := func(id string, l map[string]string) { d.res = append(d.res, res{"containers", id, l}) }
	mk("ancien", map[string]string{"newton.data": "D", "newton.run": "ancien-1"})
	mk("courant", map[string]string{"newton.data": "D", "newton.run": "inst-2"})
	mk("autre", map[string]string{"newton.data": "AUTRE", "newton.run": "x-1"})
	d.res = append(d.res, res{"volumes", "vol", map[string]string{"newton.data": "D", "newton.run": "ancien-3"}},
		res{"networks", "net", map[string]string{"newton.data": "D"}})
	if err := dockerproxy.Sweep(context.Background(), dsock, "D", "inst-"); err != nil {
		t.Fatal(err)
	}
	got := d.deletedList()
	slices.Sort(got)
	want := []string{"/containers/ancien?force=1&v=1", "/networks/net", "/volumes/vol?force=1"}
	for i := range want { // le faux démon note le chemin sans la requête
		want[i], _, _ = strings.Cut(want[i], "?")
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
}

func TestSweepWithoutDaemon(t *testing.T) {
	start := time.Now()
	err := dockerproxy.Sweep(context.Background(), filepath.Join(shortDir(t), "absent.sock"), "D", "inst-")
	if err == nil || time.Since(start) > time.Second {
		t.Fatal(err, time.Since(start))
	}
}
