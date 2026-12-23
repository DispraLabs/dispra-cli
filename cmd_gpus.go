package main

import (
	"fmt"
	"strings"
)

// gpuOffer is one GPU type a region offers (GET /regions/{region}/gpus): one whole GPU per replica, on a GPU machine rented for it.
type gpuOffer struct {
	GPUType        string `json:"gpu_type"`
	Name           string `json:"name"`
	VRAMMB         int    `json:"vram_mb"`
	LimitCPUMillis int    `json:"limit_cpu_millis"`
	LimitMemoryMB  int    `json:"limit_memory_mb"`
	InStock        bool   `json:"in_stock"`
	TypicalReadyS  int    `json:"typical_ready_s"`
}

// gpuRates are the published GPU prices, shown beside the offer: each GPU machine bills per started hour it is held; the price book is the
// bill's truth.
var gpuRates = map[string]string{"a16": "₹62/started hour", "l4": "₹95/started hour", "a100": "₹299/started hour"}

// cmdGPUs lists the GPU types of the regions given (default: india and us).
func cmdGPUs(env Env, args []string) int {
	return withClient(env, func(a *App) error {
		regions := args
		if len(regions) == 0 {
			regions = []string{"india", "us"}
		}
		all := map[string][]gpuOffer{}
		rows := [][]string{}
		for _, r := range regions {
			r = strings.ToLower(strings.TrimSpace(r))
			var out struct {
				GPUs []gpuOffer `json:"gpus"`
			}
			if err := a.get("/regions/"+esc(r)+"/gpus", &out); err != nil {
				return err
			}
			if out.GPUs == nil {
				out.GPUs = []gpuOffer{}
			}
			all[r] = out.GPUs
			for _, g := range out.GPUs {
				stock := "yes"
				if !g.InStock {
					stock = "no (deploys wait)"
				}
				rows = append(rows, []string{r, g.GPUType, firstNonEmpty(g.Name, strings.ToUpper(g.GPUType)), fmt.Sprintf("%d GB", g.VRAMMB/1024),
					fmt.Sprintf("%s / %d GB", vcpu(g.LimitCPUMillis), g.LimitMemoryMB/1024), stock, dash(gpuRates[g.GPUType])})
			}
		}
		if a.JSON {
			a.P.Result(map[string]any{"regions": all})
			return nil
		}
		if len(rows) == 0 {
			a.say("No GPUs are offered in %s right now.", strings.Join(regions, ", "))
			return nil
		}
		a.table([]string{"REGION", "GPU", "NAME", "VRAM", "MOST CPU / MEMORY", "IN STOCK", "PRICE"}, rows)
		a.say("A GPU service is always on, and a new GPU machine takes about 10 minutes.\n> Give a service one: dcloud scale <service> --gpu %s", rows[0][1])
		return nil
	})
}
