package main

import (
	"errors"
	"flag"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/DispraLabs/dispra-cli/internal/api"
)

// Object storage buckets (cloud-core 0070): S3-compatible, reached at the region's endpoint with keys of their own. A bucket is a variable owner
// ({{ uploads.BUCKET }}); linking it to a service sets AWS_ENDPOINT_URL_S3, AWS_REGION, BUCKET_NAME and a managed key on that service.

type bucket struct {
	Bkt         string  `json:"bkt"`
	Name        string  `json:"name"`
	Region      string  `json:"region"`
	City        string  `json:"city"`
	S3Name      string  `json:"s3_name"`
	Endpoint    string  `json:"endpoint"`
	AWSRegion   string  `json:"aws_region"`
	FilesURL    *string `json:"files_url"`
	Public      bool    `json:"public"`
	QuotaBytes  *int64  `json:"quota_bytes"`
	State       string  `json:"state"`
	StoredBytes int64   `json:"stored_bytes"`
	ObjectCount int64   `json:"object_count"`
	Links       []struct {
		Svc  string `json:"svc"`
		Name string `json:"name"`
	} `json:"links"`
}

type bucketKey struct {
	Key          string  `json:"key"`
	Name         string  `json:"name"`
	Permission   string  `json:"permission"`
	Prefix       string  `json:"prefix"`
	AccessKeyID  string  `json:"access_key_id"`
	Secret       string  `json:"secret_access_key,omitempty"`
	ManagedBySvc *string `json:"managed_by_svc"`
	ExpiresAt    *string `json:"expires_at"`
	RevokedAt    *string `json:"revoked_at"`
	LastUsedAt   *string `json:"last_used_at"`
}

func (a *App) buckets() ([]bucket, error) {
	var out struct {
		Buckets []bucket `json:"buckets"`
	}
	err := a.get("/environments/"+esc(a.env)+"/buckets", &out)
	return out.Buckets, err
}

// bucketByName finds a bucket of the environment by name or id.
func (a *App) bucketByName(name string) (bucket, error) {
	bs, err := a.buckets()
	if err != nil {
		return bucket{}, err
	}
	names := []string{}
	for _, b := range bs {
		if b.Bkt == name || b.Name == name {
			return b, nil
		}
		names = append(names, b.Name)
	}
	return bucket{}, a.refuse("bucket_not_found", fmt.Sprintf("No bucket %q in %s (it has: %s).", name, a.envNm, dash(strings.Join(names, ", "))))
}

func cmdBuckets(env Env, _ []string) int {
	return withTarget(env, func(a *App) error {
		bs, err := a.buckets()
		if err != nil {
			return err
		}
		if bs == nil {
			bs = []bucket{}
		}
		if a.JSON {
			a.P.Result(map[string]any{"environment": a.env, "buckets": bs})
			return nil
		}
		if len(bs) == 0 {
			a.say("%s has no buckets. Create one with: dcloud bucket create <name> --region india", a.envNm)
			return nil
		}
		rows := [][]string{}
		for _, b := range bs {
			ls := []string{}
			for _, l := range b.Links {
				ls = append(ls, firstNonEmpty(l.Name, l.Svc))
			}
			access := "private"
			if b.Public {
				access = "public"
			}
			rows = append(rows, []string{b.Name, firstNonEmpty(b.City, b.Region), size(b.StoredBytes), strconv.FormatInt(b.ObjectCount, 10), access, dash(strings.Join(ls, ", ")), b.Bkt})
		}
		a.table([]string{"BUCKET", "REGION", "STORED", "OBJECTS", "ACCESS", "LINKED", "ID"}, rows)
		return nil
	})
}

// size prints bytes in the largest binary unit that keeps a number of at least 1.
func size(b int64) string {
	switch {
	case b >= 1<<30:
		return fmt.Sprintf("%.1fGi", float64(b)/(1<<30))
	case b >= 1<<20:
		return fmt.Sprintf("%.1fMi", float64(b)/(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.1fKi", float64(b)/(1<<10))
	}
	return fmt.Sprintf("%dB", b)
}

const bucketUsage = "usage: dcloud bucket create <name> --region india|us [--public] | show <name> | public <name> on|off | quota <name> <50Gi|none> | delete <name>" +
	" | keys <name> | key create <name> <key-name> [--permission read|write|admin] [--prefix p/] [--expires 2027-03-31T00:00:00Z] | key revoke <name> <key>" +
	" | link <name> <service> [--var-prefix UPLOADS_] [--permission read|write] | unlink <name> <service> | usage <name> [--range 24h|7d|30d]"

// bucketFlags: every bucket subcommand.
func bucketFlags(fs *flag.FlagSet) func(Env, []string) int {
	region := fs.String("region", "", "create (required): india (Bangalore) or us (New Jersey)")
	public := fs.Bool("public", false, "create: anyone with the address can download its files")
	perm := fs.String("permission", "", "key create: read, write (default) or admin; link: read or write (default)")
	prefix := fs.String("prefix", "", "key create: the key reaches only object keys under this prefix")
	expires := fs.String("expires", "", "key create: when the key stops working, RFC 3339")
	varPrefix := fs.String("var-prefix", "", "link: put in front of every variable the link sets (UPLOADS_ -> UPLOADS_AWS_ENDPOINT_URL_S3)")
	rng := fs.String("range", "30d", "usage: 24h, 7d or 30d")
	return func(env Env, args []string) int {
		sub := arg(args, 0)
		if sub == "key" {
			sub = "key " + arg(args, 1)
		}
		want := map[string]int{"create": 2, "show": 2, "public": 3, "quota": 3, "delete": 2, "keys": 2, "key create": 4, "key revoke": 4, "link": 3, "unlink": 3, "usage": 2}[sub]
		if want == 0 || len(args) != want {
			return env.P.Refuse(refusal("usage", bucketUsage))
		}
		return withTarget(env, func(a *App) error {
			if sub == "create" {
				return a.bucketCreate(args[1], *region, *public)
			}
			name := args[1]
			if strings.HasPrefix(sub, "key ") {
				name = args[2]
			}
			b, err := a.bucketByName(name)
			if err != nil {
				return err
			}
			switch sub {
			case "show":
				return a.bucketShow(b)
			case "public":
				return a.bucketPublic(b, args[2])
			case "quota":
				return a.bucketQuota(b, args[2])
			case "delete":
				return a.bucketDelete(b)
			case "keys":
				return a.bucketKeys(b)
			case "key create":
				return a.bucketKeyCreate(b, args[3], *perm, *prefix, *expires)
			case "key revoke":
				return a.bucketKeyRevoke(b, args[3])
			case "link":
				return a.bucketLink(b, args[2], *varPrefix, *perm)
			case "unlink":
				return a.bucketUnlink(b, args[2])
			}
			return a.bucketUsage(b, *rng)
		})
	}
}

func (a *App) bucketCreate(name, region string, public bool) error {
	if region != "india" && region != "us" { // an environment has no region of its own: the person picks one
		return a.refuse("region_required", "Pick the bucket's region: dcloud bucket create "+name+" --region india (Bangalore) or --region us (New Jersey).")
	}
	body := map[string]any{"name": name, "region": region, "public": public}
	var b bucket
	if err := a.do("POST", "/environments/"+esc(a.env)+"/buckets", body, &b); err != nil {
		return err
	}
	if a.JSON {
		a.P.Result(b)
		return nil
	}
	a.say("Created bucket %s in %s (%s). Give it to a service with: dcloud bucket link %s <service>", b.Name, firstNonEmpty(b.City, b.Region), b.Bkt, b.Name)
	return nil
}

func (a *App) bucketShow(b bucket) error {
	if a.JSON {
		a.P.Result(b)
		return nil
	}
	files, quota := "private", "none"
	if b.FilesURL != nil {
		files = *b.FilesURL + "/<key>"
	}
	if b.QuotaBytes != nil {
		quota = size(*b.QuotaBytes)
	}
	ls := []string{}
	for _, l := range b.Links {
		ls = append(ls, firstNonEmpty(l.Name, l.Svc))
	}
	rows := [][]string{
		{"bucket", b.Name + " (" + b.Bkt + ")"}, {"region", firstNonEmpty(b.City, b.Region)}, {"state", b.State},
		{"endpoint", b.Endpoint + "  (AWS_ENDPOINT_URL_S3)"}, {"s3 region", b.AWSRegion + "  (AWS_REGION)"}, {"s3 name", b.S3Name + "  (BUCKET_NAME)"},
		{"public files", files}, {"stored", size(b.StoredBytes) + ", " + strconv.FormatInt(b.ObjectCount, 10) + " objects"}, {"quota", quota},
		{"linked", dash(strings.Join(ls, ", "))},
	}
	a.table([]string{"", ""}, rows)
	a.say("Variables can refer to it: {{ %s.BUCKET }}, {{ %s.REGION }}, {{ %s.$URL.s3 }}", b.Name, b.Name, b.Name)
	return nil
}

func (a *App) bucketPatch(b bucket, body map[string]any, done string) error {
	var nb bucket
	if err := a.do("PATCH", "/buckets/"+esc(b.Bkt), body, &nb); err != nil {
		return err
	}
	if a.JSON {
		a.P.Result(nb)
	} else {
		a.say("%s", done)
	}
	return nil
}

func (a *App) bucketPublic(b bucket, onOff string) error {
	switch onOff {
	case "on":
		return a.bucketPatch(b, map[string]any{"public": true}, "Files of "+b.Name+" are public: anyone with the address can download them. Uploading and listing still need a key.")
	case "off":
		return a.bucketPatch(b, map[string]any{"public": false}, "Files of "+b.Name+" are private.")
	}
	return a.refuse("usage", "dcloud bucket public "+b.Name+" on|off")
}

func (a *App) bucketQuota(b bucket, q string) error {
	if q == "none" {
		return a.bucketPatch(b, map[string]any{"quota_bytes": nil}, b.Name+" has no quota.")
	}
	mb, ok := mebibytes(q)
	if t, found := strings.CutSuffix(q, "Ti"); found {
		mb, ok = mebibytes(t + "Gi")
		mb *= 1024
	}
	if !ok || mb < 1024 || mb%1024 != 0 {
		return a.refuse("invalid_size", "The quota is whole Gi, like 50Gi, or none.")
	}
	return a.bucketPatch(b, map[string]any{"quota_bytes": int64(mb) << 20}, fmt.Sprintf("Uploads that would take %s past %s are refused.", b.Name, q))
}

func (a *App) bucketDelete(b bucket) error {
	if err := a.confirm(fmt.Sprintf("Delete bucket %s and every file in it (%s, %d objects)? Its keys stop at once, its links are removed, and there is no undo.", b.Name, size(b.StoredBytes), b.ObjectCount)); err != nil {
		return err
	}
	var out map[string]any
	if err := a.doAdmin("Deleting a bucket", "DELETE", "/buckets/"+esc(b.Bkt)+"?confirm_name="+url.QueryEscape(b.Name), nil, &out); err != nil {
		return err
	}
	if a.JSON {
		a.P.Result(out)
	} else {
		a.say("Deleting %s: its files are being removed. Services that were linked lose its variables at their next deployment.", b.Name)
	}
	return nil
}

func (a *App) bucketKeyList(b bucket) ([]bucketKey, error) {
	var out struct {
		Keys []bucketKey `json:"keys"`
	}
	err := a.get("/buckets/"+esc(b.Bkt)+"/keys", &out)
	return out.Keys, err
}

func (a *App) bucketKeys(b bucket) error {
	ks, err := a.bucketKeyList(b)
	if err != nil {
		return err
	}
	if ks == nil {
		ks = []bucketKey{}
	}
	if a.JSON {
		a.P.Result(map[string]any{"bkt": b.Bkt, "keys": ks})
		return nil
	}
	if len(ks) == 0 {
		a.say("%s has no keys. Make one with: dcloud bucket key create %s <key-name>, or link it to a service.", b.Name, b.Name)
		return nil
	}
	rows := [][]string{}
	for _, k := range ks {
		state := "active"
		switch {
		case k.RevokedAt != nil:
			state = "revoked"
		case k.ExpiresAt != nil:
			state = "until " + *k.ExpiresAt
		}
		by := "by hand"
		if k.ManagedBySvc != nil {
			by = "link " + *k.ManagedBySvc
		}
		used := "never"
		if k.LastUsedAt != nil {
			used = *k.LastUsedAt
		}
		rows = append(rows, []string{k.Name, k.Permission, dash(k.Prefix), k.AccessKeyID, state, by, used, k.Key})
	}
	a.table([]string{"KEY", "PERMISSION", "PREFIX", "ACCESS KEY ID", "STATE", "MADE", "LAST USED", "ID"}, rows)
	return nil
}

func (a *App) bucketKeyCreate(b bucket, name, perm, prefix, expires string) error {
	if perm == "" {
		perm = "write"
	}
	if perm != "read" && perm != "write" && perm != "admin" {
		return a.refuse("invalid_permission", "The permission is read, write or admin.")
	}
	body := map[string]any{"name": name, "permission": perm}
	if prefix != "" {
		body["prefix"] = prefix
	}
	if expires != "" {
		if _, err := time.Parse(time.RFC3339, expires); err != nil {
			return a.refuse("invalid_expires", "--expires is an RFC 3339 time, like 2027-03-31T00:00:00Z.")
		}
		body["expires_at"] = expires
	}
	var k bucketKey
	if err := a.do("POST", "/buckets/"+esc(b.Bkt)+"/keys", body, &k); err != nil {
		return err
	}
	if a.JSON {
		a.P.Result(k)
		return nil
	}
	a.say("Created key %s (%s) for %s. The secret is shown this once: store it now.", k.Name, k.Permission, b.Name)
	a.table([]string{"", ""}, [][]string{{"AWS_ENDPOINT_URL_S3", b.Endpoint}, {"AWS_REGION", b.AWSRegion}, {"BUCKET_NAME", b.S3Name},
		{"AWS_ACCESS_KEY_ID", k.AccessKeyID}, {"AWS_SECRET_ACCESS_KEY", k.Secret}})
	return nil
}

func (a *App) bucketKeyRevoke(b bucket, key string) error {
	id := key
	if !strings.HasPrefix(key, "bky_") {
		ks, err := a.bucketKeyList(b)
		if err != nil {
			return err
		}
		id = ""
		for _, k := range ks {
			if k.RevokedAt == nil && (k.Name == key || k.AccessKeyID == key) {
				id = k.Key
			}
		}
		if id == "" {
			return a.refuse("key_not_found", fmt.Sprintf("%s has no active key %q (see dcloud bucket keys %s).", b.Name, key, b.Name))
		}
	}
	if err := a.confirm(fmt.Sprintf("Revoke key %s of %s? Anything using it is refused within a minute.", key, b.Name)); err != nil {
		return err
	}
	var out map[string]any
	if err := a.do("DELETE", "/buckets/"+esc(b.Bkt)+"/keys/"+esc(id), nil, &out); err != nil {
		return err
	}
	if a.JSON {
		a.P.Result(out)
	} else {
		a.say("Revoked key %s of %s.", key, b.Name)
	}
	return nil
}

func (a *App) bucketLink(b bucket, svcName, varPrefix, perm string) error {
	svc, err := a.service(svcName)
	if err != nil {
		return err
	}
	body := map[string]any{"svc": svc.Svc}
	if varPrefix != "" {
		body["var_prefix"] = varPrefix
	}
	if perm != "" {
		if perm != "read" && perm != "write" {
			return a.refuse("invalid_permission", "A link's key is read or write.")
		}
		body["permission"] = perm
	}
	raw := map[string]any{}
	if err := a.do("POST", "/buckets/"+esc(b.Bkt)+"/links", body, &raw); err != nil {
		return err
	}
	if a.JSON {
		a.P.Result(raw)
		return nil
	}
	vars := []string{}
	if vs, ok := raw["variables"].([]any); ok {
		for _, v := range vs {
			vars = append(vars, fmt.Sprint(v))
		}
	}
	a.say("Linked %s to %s: it gets %s at its next deployment: dcloud redeploy %s", b.Name, svc.Name, strings.Join(vars, ", "), svc.Name)
	return nil
}

func (a *App) bucketUnlink(b bucket, svcName string) error {
	svc, err := a.service(svcName)
	if err != nil {
		return err
	}
	if err := a.confirm(fmt.Sprintf("Unlink %s from %s? Its key stops working and its variables are removed.", b.Name, svc.Name)); err != nil {
		return err
	}
	var out map[string]any
	if err := a.do("DELETE", "/buckets/"+esc(b.Bkt)+"/links/"+esc(svc.Svc), nil, &out); err != nil {
		return err
	}
	if a.JSON {
		a.P.Result(out)
	} else {
		a.say("Unlinked %s from %s. Redeploy it to drop the variables: dcloud redeploy %s", b.Name, svc.Name, svc.Name)
	}
	return nil
}

func (a *App) bucketUsage(b bucket, rng string) error {
	if rng != "24h" && rng != "7d" && rng != "30d" {
		return a.refuse("invalid_range", "The range is 24h, 7d or 30d.")
	}
	var u struct {
		StoredBytes int64 `json:"stored_bytes"`
		ObjectCount int64 `json:"object_count"`
		Summary     struct {
			GibMonths    float64 `json:"gib_months"`
			EgressBytes  int64   `json:"egress_bytes"`
			IngressBytes int64   `json:"ingress_bytes"`
			Requests     int64   `json:"requests"`
		} `json:"summary"`
	}
	raw := map[string]any{}
	path := "/buckets/" + esc(b.Bkt) + "/usage?" + url.Values{"range": {rng}}.Encode()
	if a.JSON {
		if err := a.get(path, &raw); err != nil {
			return err
		}
		a.P.Result(raw)
		return nil
	}
	if err := a.get(path, &u); err != nil {
		return err
	}
	s := u.Summary
	a.table([]string{"", ""}, [][]string{
		{"now", fmt.Sprintf("%s, %d objects", size(u.StoredBytes), u.ObjectCount)},
		{"storage", fmt.Sprintf("%.3f GiB-months over %s (₹2 per GiB-month)", s.GibMonths, rng)},
		{"downloads", size(s.EgressBytes) + " billed as egress (₹1.50 per GiB)"},
		{"uploads", size(s.IngressBytes) + " (free)"},
		{"requests", strconv.FormatInt(s.Requests, 10) + " (free)"},
	})
	return nil
}

// doAdmin is do for a route that needs a project admin (deleting a bucket, an IP address or a VPC; bucket keys are a developer's). `what`
// names the action ("Deleting a bucket"). A dcloud login capped below admin (the default is developer) gets the way forward instead of the
// generic "this sign-in can't do that".
func (a *App) doAdmin(what, method, path string, body, outv any) error {
	err := a.cl.Do(a.ctx, method, path, body, outv)
	var ae *api.Error
	if errors.As(err, &ae) && strings.EqualFold(ae.Code, "cli_role_cap") {
		return a.refuse("admin_sign_in_required", what+" needs an Admin sign-in, and this one is limited below that. "+
			"Run `dcloud login` again and allow Admin when you approve it, or delete it in the dashboard.")
	}
	if err != nil {
		return a.apiFail(err)
	}
	return nil
}
