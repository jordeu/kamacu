package api

import (
	"net/http"
	"net/url"
	"strconv"
)

// pageBounds keeps existing unpaginated responses when limit is omitted.
func pageBounds(w http.ResponseWriter, params url.Values) (limit, offset int, ok bool) {
	if params.Has("limit") {
		var err error
		limit, err = strconv.Atoi(params.Get("limit"))
		if err != nil || limit <= 0 {
			writeError(w, http.StatusBadRequest, "limit must be a positive integer")
			return 0, 0, false
		}
	}
	if params.Has("offset") {
		var err error
		offset, err = strconv.Atoi(params.Get("offset"))
		if err != nil || offset < 0 {
			writeError(w, http.StatusBadRequest, "offset must be a non-negative integer")
			return 0, 0, false
		}
	}
	return limit, offset, true
}

func slicePage[T any](items []T, limit, offset int) []T {
	items = items[min(offset, len(items)):]
	if limit > 0 && limit < len(items) {
		items = items[:limit]
	}
	return items
}

// Preserve the UI's array response. MCP can bound the size of long queues
// and histories without sending the entire collection over the bridge.
func writeArrayPage[T any](w http.ResponseWriter, r *http.Request, items []T) {
	limit, offset, ok := pageBounds(w, r.URL.Query())
	if ok {
		writeJSON(w, http.StatusOK, slicePage(items, limit, offset))
	}
}
