package dconfig

import (
	"strings"
	"testing"
)

func TestAutoscaleBlockIsReadAndWrittenInPlace(t *testing.T) {
	raw, err := Parse([]byte("services:\n  api:\n    size: { memory: 1Gi }\n    autoscale: { enabled: true, scale_up_at: 90, scale_down_at: 40, min_memory: 512Mi }\n    replicas: 2\n"))
	if err != nil {
		t.Fatal(err)
	}
	if s := string(raw); !strings.Contains(s, `"autoscale":{"enabled":true,"min_memory":"512Mi","scale_down_at":40,"scale_up_at":90}`) {
		t.Fatalf("json: %s", s)
	}
	if _, err := Parse([]byte("services:\n  api:\n    autoscale: { scale_up: 90 }\n")); err == nil {
		t.Fatal("a misspelt key was read")
	}
	y, err := ToYAML(map[string]any{"services": map[string]any{"api": map[string]any{"replicas": 2, "autoscale": map[string]any{"scale_up_at": 85}, "size": map[string]any{"memory": "1Gi"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if s := string(y); !(strings.Index(s, "size") < strings.Index(s, "autoscale") && strings.Index(s, "autoscale") < strings.Index(s, "replicas")) {
		t.Fatalf("order: %s", s)
	}
}
