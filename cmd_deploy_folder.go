package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/DispraLabs/dispra-cli/internal/dconfig"
	"github.com/DispraLabs/dispra-cli/internal/pack"
	"gopkg.in/yaml.v3"
)

// folderDeploy uploads the folder of a service deployed from a dcloud.yaml file and answers the upload_ref to deploy ("" for a service built
// from GitHub or an image: its deploy builds the branch head or pulls the image, as before). The archive goes straight to the uploads bucket
// through the link the API answers; it never passes through the API.
func (a *App) folderDeploy(svc service, flagPath, file string) (string, error) {
	var st struct {
		Source     string `json:"source"`
		SourceKind string `json:"source_kind"`
	}
	if err := a.get("/services/"+esc(svc.Svc)+"/settings", &st); err != nil {
		return "", err
	}
	fromFolder := st.SourceKind == "upload" || st.SourceKind == ""
	switch {
	case st.SourceKind == "repo" && flagPath != "":
		return "", a.refuse("source_is_git", svc.Name+" deploys from GitHub: push to its branch, or run dcloud deploy "+svc.Name+" without --path. To deploy it from a folder instead, set source: {path: .} in dcloud.yaml.")
	case st.SourceKind == "image" && flagPath != "":
		return "", a.refuse("source_is_image", svc.Name+" runs an image: dcloud deploy pulls it again; it has no folder to upload.")
	case !fromFolder:
		return "", nil
	}
	dir, err := folderOf(svc.Name, flagPath, file)
	if err != nil {
		return "", a.refuse("no_folder", err.Error())
	}
	tmp, err := os.CreateTemp("", "dcloud-upload-*.tar.gz")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	h := sha256.New()
	res, err := pack.Pack(dir, io.MultiWriter(tmp, h))
	if err != nil {
		return "", a.refuse("pack_failed", "The folder could not be packed: "+err.Error())
	}
	size, _ := tmp.Seek(0, io.SeekCurrent)
	if size > pack.MaxBytes {
		return "", a.refuse("folder_too_large", fmt.Sprintf("The folder packs to %s, over the 512 MiB limit. Add what the build doesn't need to .dcloudignore.", human(size)))
	}
	sum := hex.EncodeToString(h.Sum(nil))
	a.say("%s: packed %d files from %s (%s, %s compressed).", svc.Name, res.Files, dir, human(res.Bytes), human(size))
	var up struct {
		UploadRef string            `json:"upload_ref"`
		UploadURL string            `json:"upload_url"`
		Method    string            `json:"method"`
		Headers   map[string]string `json:"headers"`
	}
	if err := a.do("POST", "/services/"+esc(svc.Svc)+"/uploads", map[string]any{"sha256": sum, "size_bytes": size}, &up); err != nil {
		return "", err
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	if err := putArchive(a, up.Method, up.UploadURL, up.Headers, tmp, size); err != nil {
		return "", err
	}
	a.say("%s: uploaded.", svc.Name)
	return up.UploadRef, nil
}

// folderOf is the folder to upload: --path, else the service's source.path in file, or the nearest dcloud.yaml when none is named (relative to the file), else the folder of
// dcloud.yaml, else the current folder.
func folderOf(name, flagPath, file string) (string, error) {
	if flagPath != "" {
		return filepath.Abs(flagPath)
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	if file == "" {
		if file, err = dconfig.Find(cwd); err != nil {
			return cwd, nil
		}
	} else if file, err = filepath.Abs(file); err != nil {
		return "", err
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	var f struct {
		Services map[string]struct {
			Source *struct {
				Path string `yaml:"path"`
			} `yaml:"source"`
		} `yaml:"services"`
	}
	_ = yaml.Unmarshal(raw, &f)
	base := filepath.Dir(file)
	if s, ok := f.Services[name]; ok && s.Source != nil && s.Source.Path != "" {
		return filepath.Join(base, s.Source.Path), nil
	}
	return base, nil
}

// putArchive sends the archive to the presigned link with exactly the headers the API answered (Content-Length is part of the signature).
func putArchive(a *App, method, url string, headers map[string]string, body io.Reader, size int64) error {
	if method == "" {
		method = http.MethodPut
	}
	req, err := http.NewRequestWithContext(a.ctx, method, url, body)
	if err != nil {
		return a.refuse("upload_failed", "The upload link is not valid.")
	}
	for k, v := range headers {
		if http.CanonicalHeaderKey(k) == "Content-Length" {
			continue // the request's own length below
		}
		req.Header.Set(k, v)
	}
	req.ContentLength = size
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return a.refuse("upload_failed", "The folder could not be uploaded: the upload store is unreachable. Try again.")
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return a.refuse("upload_failed", fmt.Sprintf("The folder could not be uploaded (the store answered %d). Try again.", res.StatusCode))
	}
	return nil
}

func human(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}
