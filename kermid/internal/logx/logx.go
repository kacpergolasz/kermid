// Package logx gives each kermid area (main, bus, engine, mqtt, cmd) its own
// slog logger. Areas not listed in --logareas only log warnings and errors,
// so problems are never silent.
package logx

import (
	"fmt"
	"io"
	"log/slog"
	"strings"
)

// Areas known to kermid.
var Areas = []string{"main", "bus", "engine", "mqtt", "cmd"}

// Factory creates per-area loggers.
type Factory struct {
	w     io.Writer
	level slog.Level
	areas map[string]bool
	json  bool
}

// ParseLevel accepts debug, info, notice/warn(ing), error.
func ParseLevel(s string) (slog.Level, error) {
	switch strings.ToLower(s) {
	case "debug":
		return slog.LevelDebug, nil
	case "info", "":
		return slog.LevelInfo, nil
	case "notice", "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	}
	return 0, fmt.Errorf("bad log level %q", s)
}

// New creates a factory. areas is a comma list or "all".
func New(w io.Writer, level slog.Level, areas string, json bool) (*Factory, error) {
	f := &Factory{w: w, level: level, areas: map[string]bool{}, json: json}
	for _, a := range strings.Split(areas, ",") {
		a = strings.TrimSpace(strings.ToLower(a))
		if a == "" {
			continue
		}
		if a == "all" {
			for _, x := range Areas {
				f.areas[x] = true
			}
			continue
		}
		ok := false
		for _, x := range Areas {
			ok = ok || x == a
		}
		if !ok {
			return nil, fmt.Errorf("unknown log area %q (known: all,%s)", a, strings.Join(Areas, ","))
		}
		f.areas[a] = true
	}
	return f, nil
}

// For returns the logger of an area.
func (f *Factory) For(area string) *slog.Logger {
	lvl := f.level
	if !f.areas[area] && lvl < slog.LevelWarn {
		lvl = slog.LevelWarn
	}
	o := &slog.HandlerOptions{Level: lvl}
	var h slog.Handler
	if f.json {
		h = slog.NewJSONHandler(f.w, o)
	} else {
		h = slog.NewTextHandler(f.w, o)
	}
	return slog.New(h).With("area", area)
}
