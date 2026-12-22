package main

import (
	"net/url"
	"strings"

	"github.com/neil1taylor/vm-2-vpc/internal/api"
	"github.com/neil1taylor/vm-2-vpc/internal/moves"
	"github.com/neil1taylor/vm-2-vpc/internal/runner"
	"github.com/neil1taylor/vm-2-vpc/internal/sources"
	"github.com/neil1taylor/vm-2-vpc/internal/version"
)

// settingsOf builds what GET /settings answers, one field at a time from the config. No credential is copied: the vCenter
// and VBR addresses are cut down to their host, so a login written into an address never reaches the page.
func settingsOf(cfg config) api.Settings {
	return api.Settings{
		DefaultRegion:        moves.DefaultRegion,
		DefaultWorkerProfile: moves.DefaultWorkerProfile,
		DefaultWorkerBootGB:  moves.DefaultWorkerBootGB,
		MaxMoves:             cfg.MaxMoves,
		MaxVeeamMoves:        runner.VeeamMoveLimit,
		AccessGroup:          cfg.AccessGroupID,
		VCenter:              hostOf(cfg.VCenterURL),
		VBR:                  hostOf(cfg.VBRURL),
		HyperV:               hostOf(cfg.HyperVURL),
		OCPV:                 hostOf(cfg.OCPVURL),
		Classic:              hostOf(cfg.ClassicURL),
		PrivateEndpoints:     cfg.PrivateEndpoints,
		DefaultTags:          append([]string{}, cfg.DefaultTags...),
		Version:              version.Version,
	}
}

// settingsNow is settingsOf with the source hosts read from the sources in force, so a source a reload added, changed or
// removed shows at once. A kind with no default source in the set gives an empty host. The hosts are cut the same way.
func settingsNow(cfg config, held *sources.Holder) api.Settings {
	s := settingsOf(cfg)
	set := held.Current()
	if set == nil {
		return s
	}
	s.VCenter = hostOf(defaultURL(set, sources.VCenter))
	s.VBR = hostOf(defaultURL(set, sources.VBR))
	s.HyperV = hostOf(defaultURL(set, sources.HyperV))
	s.OCPV = hostOf(defaultURL(set, sources.OCPV))
	s.Classic = hostOf(defaultURL(set, sources.Classic))
	return s
}

// hostOf is the host, and port when there is one, of an address that may lack its scheme. An empty or unreadable address
// gives an empty host.
func hostOf(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	// A login in the address can hold a '/' or '#' that is not encoded, which would cut the authority short and leave part of
	// the password in the host. Everything up to the last '@' is dropped before the address is read.
	if at := strings.LastIndex(raw, "@"); at >= 0 {
		raw = raw[at+1:]
	} else if _, rest, ok := strings.Cut(raw, "://"); ok {
		raw = rest
	}
	raw = "https://" + raw
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Host
}
