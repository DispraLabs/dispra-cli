package main

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/DispraLabs/dispra-cli/internal/api"
	"github.com/DispraLabs/dispra-cli/internal/out"
)

// The files of a bucket, one at a time: a folder is a key that ends in /. The API answers a link that works for an hour, and the file goes
// straight between this machine and the bucket. For many files at once, an S3 client with a bucket key is the better tool.

type bucketFile struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	Folder      bool   `json:"folder"`
	Size        *int64 `json:"size"`
	ContentType string `json:"content_type"`
	ModifiedAt  string `json:"modified_at"`
	URL         string `json:"url"`
	Files       *int64 `json:"files"`
	Complete    *bool  `json:"complete"`
}

func objects(b bucket, rest string) string { return "/buckets/" + esc(b.Bkt) + "/objects" + rest }

func byKey(key string) string { return "?" + url.Values{"key": {key}}.Encode() }

// folderKey is a folder as the API takes it: "" for the top of the bucket, else ending in /.
func folderKey(s string) string {
	if s = strings.TrimPrefix(s, "/"); s == "" || strings.HasSuffix(s, "/") {
		return s
	}
	return s + "/"
}

func (a *App) bucketFiles(b bucket, folder, search string, pg paging) error {
	var res struct {
		Objects []bucketFile `json:"objects"`
	}
	folder = folderKey(folder)
	return a.listPage(objects(b, pg.query(map[string]string{"prefix": folder, "search": search})), &res, func() ([]string, [][]string, string) {
		rows := [][]string{}
		for _, o := range res.Objects {
			size, at := "-", "-"
			if !o.Folder && o.Size != nil {
				size = human(*o.Size)
			}
			if o.ModifiedAt != "" {
				at = when(o.ModifiedAt)
			}
			rows = append(rows, []string{o.Key, size, at})
		}
		none := b.Name + " is empty.\n> Put a file in it: dcloud bucket upload " + b.Name + " <file>"
		if search != "" {
			none = fmt.Sprintf("Nothing here starts with %q.", search)
		} else if folder != "" {
			none = folder + " is empty."
		}
		return []string{"FILE", "SIZE", "MODIFIED"}, rows, none
	})
}

func (a *App) bucketFile(b bucket, key string) error {
	var f bucketFile
	raw, err := a.both(objects(b, "/info"+byKey(key)), &f)
	if err != nil {
		return err
	}
	if a.JSON {
		a.P.Result(raw)
		return nil
	}
	if f.Folder {
		a.card(f.Key, out.Field{Name: "Holds", Value: f.holds()})
		return nil
	}
	fields := []out.Field{{Name: "Size", Value: f.holds()}, {Name: "Type", Value: f.ContentType}, {Name: "Modified", Value: when(f.ModifiedAt)}}
	if f.URL != "" {
		fields = append(fields, out.Field{Name: "Public address", Value: f.URL})
	}
	a.card(f.Key, fields...)
	return nil
}

// holds is a file's size, or how many files a folder has and their size ("over" when the count stopped early).
func (f bucketFile) holds() string {
	size, files := int64(0), int64(0)
	if f.Size != nil {
		size = *f.Size
	}
	if !f.Folder {
		return human(size)
	}
	if f.Files != nil {
		files = *f.Files
	}
	s := count(files, "file", "files") + ", " + human(size)
	if f.Complete != nil && !*f.Complete {
		s = "over " + s
	}
	return s
}

// bucketUpload sends one file. No key, or one ending in /, keeps the file's own name.
func (a *App) bucketUpload(b bucket, file, key string, overwrite bool) error {
	f, err := os.Open(file)
	if err != nil {
		return a.refuse("no_file", "Can't read "+file+": "+cause(err)+".")
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return a.refuse("no_file", "Can't read "+file+": "+cause(err)+".")
	}
	if !st.Mode().IsRegular() {
		return a.refuse("not_a_file", file+" is not a file. dcloud uploads one file at a time; for a folder, use an S3 client with a key (dcloud bucket key create "+b.Name+" <key-name>).")
	}
	if key = strings.TrimPrefix(key, "/"); key == "" || strings.HasSuffix(key, "/") {
		key += filepath.Base(file)
	}
	var up struct {
		Key    string `json:"key"`
		URL    string `json:"url"`
		Method string `json:"method"`
	}
	if err := a.cl.Do(a.ctx, "POST", objects(b, "/upload"), map[string]any{"key": key, "size": st.Size(), "overwrite": overwrite}, &up); err != nil {
		var ae *api.Error
		if errors.As(err, &ae) && strings.EqualFold(ae.Code, "bucket_object_exists") {
			return a.refuse("bucket_object_exists", b.Name+" already has "+key+". Run again with --overwrite to replace it, or give another name.")
		}
		return a.apiFail(err)
	}
	sp := a.spin("Uploading %s", human(st.Size()))
	defer sp.Stop()
	var body io.Reader = f
	if st.Size() == 0 {
		body = http.NoBody // else the length counts as unknown, which a bucket with a limit refuses
	}
	req, err := http.NewRequestWithContext(a.ctx, up.Method, up.URL, body)
	if err != nil {
		return a.refuse("upload_failed", "The upload link is not valid.")
	}
	req.ContentLength = st.Size()
	if t := mime.TypeByExtension(filepath.Ext(key)); t != "" {
		req.Header.Set("Content-Type", t)
	}
	if err := a.transfer(req, nil); err != nil {
		return err
	}
	sp.Stop()
	if a.JSON {
		a.P.Result(map[string]any{"bkt": b.Bkt, "key": up.Key, "size": st.Size()})
		return nil
	}
	a.done("Uploaded %s to %s (%s).", up.Key, b.Name, human(st.Size()))
	return nil
}

// bucketDownload saves a file, or a folder as a .zip. to is a file or a folder of this machine; left out, the current folder.
func (a *App) bucketDownload(b bucket, key, to string, overwrite bool) error {
	var dl struct {
		Key  string `json:"key"`
		Name string `json:"name"`
		URL  string `json:"url"`
	}
	if err := a.do("POST", objects(b, "/download"), map[string]any{"key": key}, &dl); err != nil {
		return err
	}
	name := path.Base(strings.ReplaceAll(dl.Name, `\`, "/")) // a key may hold anything: only its last part names the file
	if name == "." || name == ".." || name == "/" {
		name = "download"
	}
	if to == "" {
		to = name
	} else if st, err := os.Stat(to); (err == nil && st.IsDir()) || strings.HasSuffix(to, "/") {
		to = filepath.Join(to, name)
	}
	if _, err := os.Lstat(to); err == nil && !overwrite {
		return a.refuse("file_exists", to+" is already here. Run again with --overwrite to replace it, or say where to save it.")
	}
	tmp, err := os.CreateTemp(filepath.Dir(to), ".dcloud-download-*") // beside it, so that a broken download never leaves half a file
	if err != nil {
		return a.refuse("no_folder", "Can't save to "+filepath.Dir(to)+": "+cause(err)+".")
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	sp := a.spin("Downloading %s", key)
	defer sp.Stop()
	req, err := http.NewRequestWithContext(a.ctx, http.MethodGet, dl.URL, nil)
	if err != nil {
		return a.refuse("download_failed", "The download link is not valid.")
	}
	if err := a.transfer(req, tmp); err != nil {
		return err
	}
	st, err := tmp.Stat()
	if err == nil {
		err = tmp.Close()
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), 0o644)
	}
	if err == nil {
		err = os.Rename(tmp.Name(), to)
	}
	if err != nil {
		return a.refuse("download_failed", "Can't save "+to+": "+cause(err)+".")
	}
	sp.Stop()
	if a.JSON {
		a.P.Result(map[string]any{"bkt": b.Bkt, "key": key, "file": to, "size": st.Size()})
		return nil
	}
	a.done("Saved %s (%s).", to, human(st.Size()))
	return nil
}

// transfer sends a request to the bucket itself; into gets the answer's body.
func (a *App) transfer(req *http.Request, into io.Writer) error {
	what := "upload"
	if into != nil {
		what = "download"
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		if a.ctx.Err() != nil {
			return a.apiFail(a.ctx.Err())
		}
		return a.refuse(what+"_failed", "The "+what+" stopped: the bucket could not be reached. Try again.")
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		said, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		if strings.Contains(string(said), "<Code>QuotaExceeded</Code>") {
			return a.refuse("bucket_full", "The file doesn't fit: the bucket would go over its limit. Raise it with dcloud bucket quota.")
		}
		return a.refuse(what+"_failed", fmt.Sprintf("The bucket refused the %s (%d). Try again.", what, res.StatusCode))
	}
	if into != nil {
		if _, err := io.Copy(into, res.Body); err != nil {
			if a.ctx.Err() != nil {
				return a.apiFail(a.ctx.Err())
			}
			return a.refuse("download_failed", "The download stopped before the end. Try again.")
		}
	}
	return nil
}

func (a *App) bucketMkdir(b bucket, folder string) error {
	raw := map[string]any{}
	if err := a.do("POST", objects(b, "/folder"), map[string]any{"key": folderKey(folder)}, &raw); err != nil {
		return err
	}
	if a.JSON {
		a.P.Result(raw)
		return nil
	}
	a.done("Created %v in %s.", raw["key"], b.Name)
	return nil
}

// bucketRm deletes a file, or a folder with everything in it: the API does a few seconds' worth at a time.
func (a *App) bucketRm(b bucket, key string) error {
	var f bucketFile
	if err := a.get(objects(b, "/info"+byKey(key)), &f); err != nil {
		return err
	}
	q := fmt.Sprintf("Delete %s from %s (%s)? There is no undo.", key, b.Name, f.holds())
	if f.Folder {
		q = fmt.Sprintf("Delete %s from %s with everything in it (%s)? There is no undo.", key, b.Name, f.holds())
	}
	if err := a.confirm(q); err != nil {
		return err
	}
	sp := a.spin("Deleting %s", key)
	defer sp.Stop()
	files := int64(0)
	for {
		var res struct {
			Files int64 `json:"files"`
			Done  bool  `json:"done"`
		}
		if err := a.do("DELETE", objects(b, byKey(key)), nil, &res); err != nil {
			return err
		}
		files += res.Files
		if res.Done {
			break
		}
	}
	sp.Stop()
	if a.JSON {
		a.P.Result(map[string]any{"bkt": b.Bkt, "key": key, "files": files, "done": true})
		return nil
	}
	if f.Folder {
		a.done("Deleted %s with %s.", key, count(files, "file", "files"))
	} else {
		a.done("Deleted %s.", key)
	}
	return nil
}

// cause is a file error without the operation and the path, which the message says already.
func cause(err error) string {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}
