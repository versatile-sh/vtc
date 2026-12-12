package playwright

import (
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
)

// originsOf lists the origins the application is served from, as the config gives them: each project's baseURL and each webServer's url or port.
// It is empty when the config names none, and the caller then treats every frame of another origin as possibly the application's.
func originsOf(webServer json.RawMessage, baseURLs func(func(string))) []string {
	set := map[string]bool{}
	add := func(raw string) {
		if u, err := url.Parse(raw); err == nil && u.Scheme != "" && u.Host != "" {
			set[u.Scheme+"://"+u.Host] = true
		}
	}
	baseURLs(add)
	type one struct {
		URL  string `json:"url"`
		Port int    `json:"port"`
	}
	var list []one
	var single one
	switch {
	case json.Unmarshal(webServer, &list) == nil && len(list) > 0:
	case json.Unmarshal(webServer, &single) == nil && (single.URL != "" || single.Port > 0):
		list = []one{single}
	}
	for _, s := range list {
		add(s.URL)
		if s.Port > 0 {
			for _, host := range []string{"localhost", "127.0.0.1"} {
				add("http://" + host + ":" + strconv.Itoa(s.Port))
			}
		}
	}
	out := make([]string, 0, len(set))
	for o := range set {
		out = append(out, o)
	}
	slices.Sort(out)
	return out
}
