package dconfig

import "testing"

func TestBucketsAndNetwork(t *testing.T) {
	const ok = "services:\n  web:\n    buckets: { uploads: {}, reports: { permission: read, var_prefix: R } }\n    network: { subnet: backend/app, static_ip: '' }\nbuckets:\n  uploads: { region: india, quota: 50Gi, cors: [{ allowed_origins: ['*'], allowed_methods: [GET], max_age_s: 60 }] }\n"
	if _, err := Parse([]byte(ok)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"buckets: { a: { regoin: us } }\n", "services: { web: { network: { ip: a } } }\n", "services: { web: { buckets: { a: { prefix: b } } } }\n"} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("%q was read", bad)
		}
	}
}
