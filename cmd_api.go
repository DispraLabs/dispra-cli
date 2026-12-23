package main

import (
	"encoding/json"
	"flag"
	"strings"
)

// apiFlags: `dcloud api METHOD PATH [--data JSON]`, the developer API with the CLI's sign-in (any /v1/cloud route the person or the
// DCLOUD_TOKEN key may call: the same checks apply). It prints the answer's data as JSON, on stdout: this is the one command whose output is the API's. The docs' samples use it for every route
// without a command of its own.
func apiFlags(fs *flag.FlagSet) func(Env, []string) int {
	data := fs.String("data", "", "the request body, as JSON")
	return func(env Env, args []string) int {
		a, err := open(env)
		if err != nil {
			return exit(err)
		}
		defer a.close()
		method, path := strings.ToUpper(arg(args, 0)), arg(args, 1)
		switch method {
		case "GET", "POST", "PUT", "PATCH", "DELETE":
		default:
			return exit(a.refuse("invalid_arguments", "usage: dcloud api GET|POST|PUT|PATCH|DELETE /v1/cloud/... [--data '{...}']"))
		}
		path = strings.TrimPrefix(path, "/v1/cloud")
		if !strings.HasPrefix(path, "/") {
			return exit(a.refuse("invalid_arguments", "The path starts with /v1/cloud/, as in the API reference."))
		}
		var body any
		if *data != "" {
			if err := json.Unmarshal([]byte(*data), &body); err != nil {
				return exit(a.refuse("invalid_arguments", "--data is not JSON: "+err.Error()))
			}
		}
		var out json.RawMessage
		if err := a.do(method, path, body, &out); err != nil {
			return exit(err)
		}
		var v any
		_ = json.Unmarshal(out, &v)
		a.P.Result(v)
		return 0
	}
}
