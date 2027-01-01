package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// The product's sound packs come from musica.studio, as synp's spec/download.md says: one address is built
// in, and the server answers which packs there are, in which version and where each file is. A pack that is
// there is only replaced by one that arrived whole.

// Variables, so that a test need not wait for them.
var (
	packPause = 2 * time.Second  // before the second try; twice that before the third and last
	packStall = 20 * time.Second // a connection that brings nothing for this long is let go
)

type packRecord struct {
	UID    string `json:"uid"`
	Title  string `json:"title"`
	Status string `json:"status"`
	Reason string `json:"reason"`
	File   string `json:"file"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	URL    string `json:"url"`
}

// packsPut is packs.json in the packs' folder: each file this setup put there and its pack's uid. Nothing
// else is ever replaced or removed.
type packsPut map[string]string

// packsDir is this OS's folder for the packs, "" when the product has none.
func packsDir() string {
	for _, f := range man.Packs.Folders {
		if f.OS == runtime.GOOS && man.Packs.URL != "" {
			return rooted(expand(f.To))
		}
	}
	return ""
}

func loadPut(dir string) packsPut {
	put := packsPut{}
	if b, err := os.ReadFile(filepath.Join(dir, "packs.json")); err == nil && json.Unmarshal(b, &put) != nil {
		log.Print("packs.json is damaged")
	}
	if put == nil { // it held null
		put = packsPut{}
	}
	return put
}

func (put packsPut) save(dir string) error {
	b, _ := json.MarshalIndent(put, "", "  ")
	return writeFile(filepath.Join(dir, "packs.json"), b, 0o644)
}

// has is whether a file of the pack uid is there, or with "" of any pack.
func (put packsPut) has(dir, uid string) bool {
	for file, of := range put {
		if _, err := os.Stat(filepath.Join(dir, file)); err == nil && (uid == "" || uid == of) {
			return true
		}
	}
	return false
}

// syncPacks gets the packs this product should have and does not, telling show how far it is. It returns the
// bytes it set out to get, and whether a pack could not be had that there is no older copy of either. One the
// server does not give out is not missing: there is nothing to wait for.
func syncPacks(show func(done, total int64, what string)) (total int64, missing bool) {
	dir := packsDir()
	if dir == "" {
		return 0, false
	}
	show(0, 0, "asking for sounds")
	var list struct{ Packs []packRecord }
	put := loadPut(dir)
	err := again("the list of packs", func() error {
		return fetch(packsAddress(), func(r io.Reader) error {
			return json.NewDecoder(io.LimitReader(r, 1<<20)).Decode(&list)
		})
	})
	if err != nil {
		return 0, !put.has(dir, "")
	}

	var get []packRecord
	for _, r := range list.Packs {
		if r.Status != "available" {
			log.Printf("pack %s is not available: %s", r.Title, r.Reason)
			continue
		}
		if r.UID == "" || !plainName(r.File) {
			log.Printf("pack %s is passed over: uid %q, file %q", r.Title, r.UID, r.File)
			continue
		}
		path := filepath.Join(dir, r.File)
		switch sum, err := fileSum(path); {
		case err == nil && strings.EqualFold(sum, r.SHA256):
			if put[r.File] != r.UID { // cut off before it was noted
				put[r.File] = r.UID
				put.save(dir)
			}
		case err == nil && put[r.File] == "":
			log.Printf("pack %s is passed over: %s is not from this setup", r.Title, path)
		default:
			get = append(get, r)
			total += r.Size
		}
	}
	var done int64
	for _, r := range get {
		what := "downloading sounds  " + r.Title
		err := again(what, func() error {
			return r.take(dir, put, func(n int64) { show(done+min(n, r.Size), total, what) })
		})
		if err == nil {
			log.Printf("got the sounds  %s", r.Title)
		} else {
			missing = missing || !put.has(dir, r.UID)
		}
		done += r.Size
		show(done, total, what)
	}
	return total, missing
}

// take downloads the pack beside its place, checks it, and only then puts it there.
func (r packRecord) take(dir string, put packsPut, got func(int64)) error {
	if root == "" {
		if err := ownFolder(dir); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	dst := filepath.Join(dir, r.File)
	tmp := dst + ".new"
	defer os.Remove(tmp) // gone already when it was put in place
	err := fetch(r.URL, func(body io.Reader) error {
		f, err := os.Create(tmp)
		if err != nil {
			return err
		}
		defer f.Close()
		for n := int64(0); n <= r.Size; got(n) {
			m, err := io.CopyN(f, body, 64<<10)
			n += m
			if err == io.EOF {
				return f.Close()
			} else if err != nil {
				return err
			}
		}
		return errors.New("more came than the server named")
	})
	if err != nil {
		return err
	}
	if sum, err := fileSum(tmp); err != nil || !strings.EqualFold(sum, r.SHA256) {
		return errors.New("the download does not match its sha256")
	}
	put[r.File] = r.UID // noted first, so that a setup cut off here knows the file as its own
	if err := put.save(dir); err != nil {
		return err
	}
	if err := swapIn(tmp, dst); err != nil {
		return err
	}
	for file, uid := range put { // the name this pack had before
		if uid == r.UID && file != r.File {
			os.Remove(filepath.Join(dir, file))
			delete(put, file)
		}
	}
	return put.save(dir)
}

// removePacks takes away what this setup put in the packs' folder, and the folders that leaves empty.
func removePacks() error {
	dir := packsDir()
	if dir == "" {
		return nil
	}
	for file := range loadPut(dir) {
		path := filepath.Join(dir, file)
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		os.Remove(path + ".old")
	}
	os.Remove(filepath.Join(dir, "packs.json"))
	for range 3 { // Packs, the product's folder and the publisher's
		os.Remove(dir)
		dir = filepath.Dir(dir)
	}
	return nil
}

func fileSum(file string) (string, error) {
	b, err := os.ReadFile(file)
	return fmt.Sprintf("%x", sha256.Sum256(b)), err
}

// plainName is whether name is a pack's, and one file in the folder it is put in on every OS.
func plainName(name string) bool {
	return filepath.IsLocal(name) && strings.HasSuffix(name, ".synpack") && name[0] != '.' &&
		!strings.ContainsAny(name, `/\:*?"<>|`) && !strings.ContainsFunc(name, unicode.IsControl)
}

// packsAddress asks for everything this version of the product should have on this OS.
func packsAddress() string {
	system := strings.Replace(runtime.GOOS, "darwin", "macos", 1)
	return man.Packs.URL + "?" + url.Values{"product": {man.Packs.Product}, "version": {man.Product.Version}, "os": {system}}.Encode()
}

// noUse is a failure that trying again will not change.
type noUse struct{ error }

// again runs f until it works, three times at most.
func again(what string, f func() error) (err error) {
	for try := range 3 {
		if try > 0 {
			time.Sleep(packPause * time.Duration(try))
		}
		if err = f(); err == nil {
			return nil
		}
		log.Printf("%s: %v", what, err)
		if errors.As(err, new(noUse)) {
			break
		}
	}
	return err
}

// secure refuses any address but https, except on this computer, for tests.
func secure(u *url.URL) error {
	if h := u.Hostname(); u.Scheme == "https" || u.Scheme == "http" && (h == "localhost" || h == "127.0.0.1") {
		return nil
	}
	return noUse{fmt.Errorf("%s is not an https address", u)}
}

var packClient = &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
	if len(via) > 5 {
		return noUse{errors.New("too many redirects")}
	}
	return secure(req.URL)
}}

// fetch gives use the body at addr, and lets go of a connection that stands still.
func fetch(addr string, use func(io.Reader) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	stall := time.AfterFunc(packStall, cancel)
	defer stall.Stop()
	req, err := http.NewRequestWithContext(ctx, "GET", addr, nil)
	if err != nil {
		return noUse{err}
	}
	if err := secure(req.URL); err != nil {
		return err
	}
	req.Header.Set("User-Agent", man.Product.Name+"-setup")
	res, err := packClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		err = fmt.Errorf("%s: %s", addr, res.Status)
		wait, _ := strconv.Atoi(res.Header.Get("Retry-After"))
		if res.StatusCode != http.StatusTooManyRequests && res.StatusCode < 500 || wait > 30 {
			return noUse{err}
		}
		time.Sleep(time.Duration(max(0, wait)) * time.Second)
		return err
	}
	return use(alive{res.Body, stall})
}

// alive puts off the end of a connection for as long as it brings something.
type alive struct {
	io.Reader
	stall *time.Timer
}

func (a alive) Read(b []byte) (int, error) {
	n, err := a.Reader.Read(b)
	if n > 0 {
		a.stall.Reset(packStall)
	}
	return n, err
}
