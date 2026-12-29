package main

import (
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

// escapePath escapes each segment of a slash separated path for use in a URL.
func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}

// publishedPaths maps repository paths to the names they are published under.
// Netlify refuses "#" and "?" and treats paths case-insensitively, so those are
// replaced and clashes numbered.
func publishedPaths(entries []treeEntry) map[string]string {
	replace := strings.NewReplacer("#", "_hash_", "?", "_q_", `\`, "_")
	safe := map[string]string{} // repository path prefix -> published prefix
	used := map[string]bool{}   // lower-cased published prefixes
	// "files/index.html" is the tree page itself.
	used["index.html"] = true
	out := map[string]string{}
	for _, e := range entries {
		var src, dst string
		for i, seg := range strings.Split(e.Path, "/") {
			if i > 0 {
				src, dst = src+"/", dst+"/"
			}
			src += seg
			if s, ok := safe[src]; ok {
				dst = s
				continue
			}
			name := replace.Replace(strings.Map(func(r rune) rune {
				if unicode.IsControl(r) {
					return '_'
				}
				return r
			}, clean(seg)))
			candidate := dst + name
			for n := 2; used[strings.ToLower(candidate)]; n++ {
				candidate = dst + name + "~" + strconv.Itoa(n)
			}
			used[strings.ToLower(candidate)] = true
			safe[src], dst = candidate, candidate
		}
		out[e.Path] = dst
	}
	return out
}
