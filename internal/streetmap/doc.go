// Package streetmap draws a small street map around a place from
// OpenStreetMap tiles. It keeps to the tile server's usage policy: an
// app-specific User-Agent, at most two downloads at a time, and every tile
// kept for a week instead of downloaded again. The PWA shows the
// attribution the policy asks for.
package streetmap
