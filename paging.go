package main

import (
	"flag"
	"fmt"
	"net/url"
	"strconv"

	"github.com/DispraLabs/dispra-cli/internal/api"
)

// Every list is paged one way: --limit, and --page (a number) or --cursor (next_cursor of the page before).

const maxCounted = 10000 // where the API stops counting, and as far as --page reaches

type paging struct {
	limit, page *int
	cursor      *string
}

// pagingFlags adds --limit, --page and --cursor. def 0 leaves the size to the API; of names what they are for ("deliveries: ").
func pagingFlags(fs *flag.FlagSet, def int, of string) paging {
	limit := "how many a page (1 to 100)"
	if def == 0 {
		limit = "how many a page (1 to 100; default: the server's)"
	}
	return paging{
		limit:  fs.Int("limit", def, of+limit),
		page:   fs.Int("page", 0, of+"the page to show, from 1"),
		cursor: fs.String("cursor", "", of+"the next page (next_cursor of the previous one)"),
	}
}

// query is the request's query: the page asked for, and what is set of more.
func (p paging) query(more map[string]string) string {
	q := url.Values{}
	if *p.limit != 0 {
		q.Set("limit", strconv.Itoa(*p.limit))
	}
	if *p.page != 0 {
		q.Set("page", strconv.Itoa(*p.page))
	}
	if *p.cursor != "" {
		q.Set("cursor", *p.cursor)
	}
	for k, v := range more {
		if v != "" {
			q.Set(k, v)
		}
	}
	if len(q) == 0 {
		return ""
	}
	return "?" + q.Encode()
}

// sayPlace says where a page stands: "Page 1 of 3 · 132 in all", and how to get the next one.
func (a *App) sayPlace(pg *api.Pagination) {
	if pg == nil {
		return
	}
	line, next := "", ""
	if pg.CurrentPage != nil && pg.TotalPages != nil && pg.Total != nil {
		more := ""
		if *pg.Total >= maxCounted {
			more = "+"
		}
		if *pg.TotalPages > 1 {
			line = fmt.Sprintf("Page %d of %d%s · %d%s in all", *pg.CurrentPage, *pg.TotalPages, more, *pg.Total, more)
		}
		if pg.HasMore && *pg.CurrentPage < *pg.TotalPages {
			next = "--page " + strconv.Itoa(*pg.CurrentPage+1)
		}
	}
	if next == "" && pg.NextCursor != "" {
		next = "--cursor " + pg.NextCursor
	}
	if next != "" {
		if line != "" {
			line += "\n"
		}
		line += "> Next page, the same command with: " + next
	}
	if line != "" {
		a.say("%s", line)
	}
}

// getAll reads every page of a list, a hundred at a time.
func getAll[T any](a *App, path, key string) ([]T, error) {
	var all []T
	for cursor := ""; ; {
		q := url.Values{"limit": {"100"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var p pagedRaw
		if err := a.get(path+"?"+q.Encode(), &p); err != nil {
			return nil, err
		}
		page := map[string][]T{}
		if err := p.list(key, &page); err != nil {
			return nil, err
		}
		all = append(all, page[key]...)
		if p.place == nil || p.place.NextCursor == "" || p.place.NextCursor == cursor {
			return all, nil
		}
		cursor = p.place.NextCursor
	}
}
