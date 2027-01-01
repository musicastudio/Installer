package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// packServer answers as musica.studio's does, and goes wrong when told to.
type packServer struct {
	*httptest.Server
	packs []map[string]any  // the list
	files map[string]string // path to bytes
	fail  map[string]func(w http.ResponseWriter, try int)
	asked map[string]int // path to how often
	query string         // the last list's
}

func (s *packServer) offer(uid, version, file, data string) map[string]any {
	path := "/files/" + uid + version
	sum := sha256.Sum256([]byte(data))
	s.files[path] = data
	p := map[string]any{"uid": uid, "title": file, "version": version, "status": "available", "file": file,
		"size": len(data), "sha256": hex.EncodeToString(sum[:]), "url": s.URL + path, "new-member": 1}
	s.packs = append(s.packs, p)
	return p
}

// newPacks is a server, and a setup whose packs come from it, under a temporary root.
func newPacks(t *testing.T) (*packServer, string) {
	s := &packServer{files: map[string]string{}, fail: map[string]func(http.ResponseWriter, int){}, asked: map[string]int{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.asked[r.URL.Path]++
		if f := s.fail[r.URL.Path]; f != nil {
			f(w, s.asked[r.URL.Path])
		} else if r.URL.Path == "/v1/" {
			s.query = r.URL.RawQuery
			json.NewEncoder(w).Encode(map[string]any{"packs": s.packs, "patches": []int{}})
		} else if data, ok := s.files[r.URL.Path]; ok {
			w.Write([]byte(data))
		} else {
			w.WriteHeader(404)
		}
	}))
	man = loadManifest()
	man.Packs.URL = s.URL + "/v1/"
	root = t.TempDir()
	pause, stall := packPause, packStall
	packPause, packStall = time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { s.Close(); root, pay, packPause, packStall = "", nil, pause, stall })
	return s, packsDir()
}

func quiet(int64, int64, string) {}

func (s *packServer) want(t *testing.T, dir, file, data string) {
	t.Helper()
	if b, _ := os.ReadFile(filepath.Join(dir, file)); string(b) != data {
		t.Errorf("%s holds %.20q, want %.20q", file, b, data)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*.new")); left != nil {
		t.Errorf("left behind: %q", left)
	}
}

func TestPacks(t *testing.T) {
	s, dir := newPacks(t)
	if total, missing := syncPacks(quiet); total != 0 || missing {
		t.Errorf("an empty list: %d bytes, missing %v", total, missing)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Error("a folder was made for nothing")
	}
	if want := "os=" + strings.Replace(runtime.GOOS, "darwin", "macos", 1) + "&product=fsvr&version=" + man.Product.Version; s.query != want {
		t.Errorf("asked %q, want %q", s.query, want)
	}

	big := strings.Repeat("sound", 100000)
	a, b := s.offer("A", "1.0.0", "A Pack.synpack", big), s.offer("B", "1.0.0", "B.synpack", "bee")
	var last int64
	total, missing := syncPacks(func(done, all int64, _ string) {
		if done < last || all != 0 && done > all {
			t.Errorf("progress went from %d to %d of %d", last, done, all)
		}
		last = done
	})
	if want := int64(len(big) + 3); total != want || last != want || missing {
		t.Errorf("got %d of %d bytes, missing %v", last, total, missing)
	}
	s.want(t, dir, "A Pack.synpack", big)
	s.want(t, dir, "B.synpack", "bee")

	// What is there is not asked for again, also when packs.json was lost.
	os.Remove(filepath.Join(dir, "packs.json"))
	syncPacks(quiet)
	if s.asked["/files/A1.0.0"] != 1 {
		t.Error("downloaded what it had")
	}

	// A damaged file is replaced, a pack under a new name leaves the old one, and the server may go back a version.
	os.WriteFile(filepath.Join(dir, "A Pack.synpack"), []byte("damaged"), 0o644)
	s.packs = []map[string]any{a}
	s.offer("B", "0.9.0", "Bee.synpack", "older")
	syncPacks(quiet)
	s.want(t, dir, "A Pack.synpack", big)
	s.want(t, dir, "Bee.synpack", "older")
	if _, err := os.Stat(filepath.Join(dir, "B.synpack")); err == nil {
		t.Error("the pack is there under both names")
	}

	// What is withdrawn, or no longer listed, stays, and is not missing.
	a["status"] = "unavailable"
	s.packs = []map[string]any{a, {"uid": "C", "status": "something new"}}
	if _, missing := syncPacks(quiet); missing {
		t.Error("an unavailable pack counts as missing")
	}
	s.want(t, dir, "A Pack.synpack", big)
	s.want(t, dir, "Bee.synpack", "older")

	// A file someone else put there is theirs, before and after an uninstall.
	os.WriteFile(filepath.Join(dir, "B.synpack"), []byte("mine"), 0o644)
	s.packs = []map[string]any{b}
	syncPacks(quiet)
	s.want(t, dir, "B.synpack", "mine")
	if err := removePacks(); err != nil {
		t.Error(err)
	}
	s.want(t, dir, "B.synpack", "mine")
	if left, _ := os.ReadDir(dir); len(left) != 1 {
		t.Errorf("uninstall left %v", left)
	}
}

func TestPacksFail(t *testing.T) {
	status := func(code int, after string) func(http.ResponseWriter, int) {
		return func(w http.ResponseWriter, _ int) { w.Header().Set("Retry-After", after); w.WriteHeader(code) }
	}
	cut := func(w http.ResponseWriter, _ int) { w.Header().Set("Content-Length", "9"); w.Write([]byte("ne")) }
	const fresh = "{}" // the newer pack, and a list too, so that standing still is all that fails
	stand := func(w http.ResponseWriter, _ int) {
		w.(http.Flusher).Flush()
		time.Sleep(400 * time.Millisecond)
		w.Write([]byte(fresh))
	}
	signIn := func(w http.ResponseWriter, _ int) { w.Write([]byte("<html>Welcome to our hotel</html>")) }
	for _, c := range []struct {
		name  string
		fail  func(http.ResponseWriter, int)
		tries int
	}{
		{"server error", status(500, ""), 3}, {"busy", status(429, "0"), 3}, {"busy for long", status(503, "3600"), 1},
		{"not found", status(404, ""), 1}, {"cut off", cut, 3}, {"standing still", stand, 3},
		{"another page", signIn, 3},
		{"endless", func(w http.ResponseWriter, _ int) { w.Write(bytes.Repeat([]byte(" "), 2<<20)) }, 3},
		{"redirect to http", func(w http.ResponseWriter, _ int) {
			w.Header().Set("Location", "http://example.com/")
			w.WriteHeader(302)
		}, 1},
		{"redirects in a circle", func(w http.ResponseWriter, _ int) { w.Header().Set("Location", "?"); w.WriteHeader(302) }, 6},
	} {
		for _, path := range []string{"/v1/", "/files/A2"} {
			t.Run(c.name+" "+path, func(t *testing.T) {
				s, dir := newPacks(t)
				s.fail[path] = c.fail
				s.offer("A", "2", "A.synpack", fresh)
				s.offer("B", "1", "B.synpack", "bee")
				if _, missing := syncPacks(quiet); !missing {
					t.Error("nothing is missing")
				}
				if s.asked[path] != c.tries {
					t.Errorf("asked %d times, want %d", s.asked[path], c.tries)
				}
				if path != "/v1/" { // one that fails does not hold back the other
					s.want(t, dir, "B.synpack", "bee")
				}
				s.want(t, dir, "A.synpack", "")

				// With an older one there, that stays, and nothing is missing.
				os.MkdirAll(dir, 0o755)
				os.WriteFile(filepath.Join(dir, "A.synpack"), []byte("old"), 0o644)
				packsPut{"A.synpack": "A"}.save(dir)
				if _, missing := syncPacks(quiet); missing {
					t.Error("the older pack counts as missing")
				}
				s.want(t, dir, "A.synpack", "old")

				// And it is replaced once the server is well again.
				delete(s.fail, path)
				syncPacks(quiet)
				s.want(t, dir, "A.synpack", fresh)
			})
		}
	}

	s, dir := newPacks(t)
	s.offer("A", "1", "A.synpack", "new")
	s.fail["/files/A1"] = func(w http.ResponseWriter, try int) {
		if try < 3 {
			w.WriteHeader(502)
		} else {
			w.Write([]byte("new"))
		}
	}
	if _, missing := syncPacks(quiet); missing {
		t.Error("the third try did not count")
	}
	s.want(t, dir, "A.synpack", "new")
	s.Close()
	if _, missing := syncPacks(quiet); missing {
		t.Error("missing without a connection, with the packs there")
	}
	os.RemoveAll(dir)
	if _, missing := syncPacks(quiet); !missing {
		t.Error("not missing without a connection")
	}
}

// TestPacksRefuse: a record that could reach outside the folder, or an address that is not safe, is passed over.
func TestPacksRefuse(t *testing.T) {
	for _, name := range []string{"../A.synpack", `..\A.synpack`, "/A.synpack", `C:\A.synpack`, "C:A.synpack", "x/A.synpack",
		".synpack", ".A.synpack", "A.synpack:x.synpack", "A?.synpack", "A\n.synpack", "A.exe", "", "packs.json"} {
		s, _ := newPacks(t)
		s.offer("A", "1", name, "new")
		syncPacks(quiet)
		if s.asked["/files/A1"] != 0 {
			t.Errorf("%q was taken", name)
		}
		if left, _ := os.ReadDir(root); len(left) != 0 {
			t.Errorf("%q left %v", name, left)
		}
	}
	for _, addr := range []string{"http://example.com/a", "ftp://localhost/a", "file:///C:/a", "http://localhost.example.com/a", "/a", "", "::"} {
		if err := fetch(addr, nil); err == nil || again("", func() error { return err }) == nil {
			t.Errorf("fetched %q", addr)
		}
	}
}

// TestInstallPacks: what an install does when the packs cannot be had.
func TestInstallPacks(t *testing.T) {
	s, dir := newPacks(t)
	s.offer("A", "1", "A.synpack", "sound")
	payload := func(body string) {
		var buf bytes.Buffer
		z := zip.NewWriter(&buf)
		w, _ := z.Create("CLAP/FSVR.clap")
		w.Write([]byte(body))
		z.Close()
		pay, _ = zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	}
	clap := filepath.Join(filepath.VolumeName(os.TempDir())+string(filepath.Separator), "clap")
	st := state{Dirs: map[string]string{"clap": clap}}
	plugin := func() string {
		b, _ := os.ReadFile(filepath.Join(root, "clap", "FSVR.clap"))
		return string(b)
	}
	down := func(w http.ResponseWriter, _ int) { w.WriteHeader(500) }

	for _, required := range []bool{false, true} {
		man.Packs.Required = required
		s.fail["/v1/"] = down
		payload("one")
		var p progress
		if err := install(st, &p); err != nil || plugin() != "one" {
			t.Fatalf("a window's install without packs: %v", err)
		}
		if p.lacksSounds() != required {
			t.Errorf("required %v: the last step says sounds are missing: %v", required, p.lacksSounds())
		}
		payload("two")
		if err := install(st, nil); (err != nil) != required || (plugin() == "two") == required {
			t.Errorf("required %v: a silent update without packs: %v, and %q is there", required, err, plugin())
		}

		delete(s.fail, "/v1/") // the server is back
		p.reset()
		if err := install(st, &p); err != nil || p.lacksSounds() {
			t.Errorf("a second go: %v", err)
		}
		s.want(t, dir, "A.synpack", "sound")
		if done, total, _, _, _ := p.get(); done != total {
			t.Errorf("progress ends at %d of %d", done, total)
		}
		s.fail["/v1/"] = down
		payload("three")
		if err := install(st, nil); err != nil || plugin() != "three" {
			t.Errorf("a silent update with the packs there: %v", err)
		}
		if err := uninstall(nil); err != nil {
			t.Error(err)
		}
		if _, err := os.Stat(dir); err == nil {
			t.Error("uninstall left the packs' folder")
		}
		// The first silent install ever goes on, with no window to ask.
		if err := install(st, nil); err != nil {
			t.Errorf("a first silent install without packs: %v", err)
		}
		uninstall(nil)
	}
}

// TestUpdatePacks: with the version current, the login's check still gets the packs.
func TestUpdatePacks(t *testing.T) {
	s, dir := newPacks(t)
	s.files["/latest.json"] = fmt.Sprintf(`{"version": %q}`, man.Product.Version)
	man.Updates.URL = s.URL + "/latest.json"
	s.offer("A", "1", "A.synpack", "sound")
	b, _ := json.Marshal(state{Version: man.Product.Version})
	writeFile(filepath.Join(dataDir(), "install.json"), b, 0o644)
	if err := checkUpdate(); err != nil {
		t.Fatal(err)
	}
	s.want(t, dir, "A.synpack", "sound")
}
