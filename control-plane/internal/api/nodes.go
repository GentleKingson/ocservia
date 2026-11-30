package api

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/GentleKingson/ocservia/control-plane/internal/database"
	"github.com/GentleKingson/ocservia/control-plane/internal/telemetry"
	telemetrystore "github.com/GentleKingson/ocservia/control-plane/internal/telemetry/store"
	"github.com/google/uuid"
)

type NodeReader interface {
	ListNodesInWorkspace(context.Context, uuid.UUID, telemetrystore.NodeQuery, []string) ([]telemetry.Node, bool, error)
	FleetSummary(context.Context, uuid.UUID) (telemetrystore.FleetSummary, error)
	GetNode(context.Context, uuid.UUID) (telemetry.Node, error)
	ListSessions(context.Context, uuid.UUID, telemetrystore.SessionQuery) ([]telemetrystore.ReadSession, bool, error)
	ListIPBans(context.Context, uuid.UUID, string, string, int) ([]telemetry.IPBan, bool, error)
	History(context.Context, uuid.UUID, string, string, time.Time, time.Time) ([]telemetry.HistoryPoint, error)
}

var _ NodeReader = (*telemetry.Service)(nil)

func (s *Server) listNodes(w http.ResponseWriter, r *http.Request) {
	if s.nodes == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "https://ocservia.dev/problems/telemetry-unavailable", "Telemetry unavailable", "the telemetry read model is unavailable")
		return
	}
	params := r.URL.Query()
	q := telemetrystore.NodeQuery{Search: strings.TrimSpace(params.Get("q")), Sort: params.Get("sort")}
	var limitOK bool
	q.Limit, limitOK = pageSize(r, 50)
	cursor := params.Get("cursor")
	id, key, compound := strings.Cut(cursor, "~")
	var cursorOK bool
	q.After, cursorOK = parseOptionalUUIDv7(id)
	var cursorErr error
	switch q.Sort {
	case "", "id":
		cursorOK = cursorOK && !compound
	case "name":
		q.Name = key
		cursorOK = cursorOK && (cursor == "" || compound && q.After != uuid.Nil && validListText(key, 512))
	case "heartbeat":
		cursorOK = cursorOK && (cursor == "" || compound && q.After != uuid.Nil)
		if key != "" {
			var value time.Time
			value, cursorErr = time.Parse(time.RFC3339Nano, key)
			q.Heartbeat = &value
		}
	default:
		cursorOK = false
	}
	var agentStates []string
	if !limitOK || !cursorOK || cursorErr != nil || !validListText(q.Search, 256) ||
		!parseNodeFilter(params, "trust", &q.Trust, "pending", "active", "revoked") ||
		!parseNodeFilter(params, "connection", &q.Connection, "online", "offline") ||
		!parseNodeFilter(params, "freshness", &q.Freshness, "fresh", "stale", "never") ||
		!parseNodeFilter(params, "path", &q.Path, "direct", "relay", "unknown") ||
		!parseNodeFilter(params, "agent", &agentStates, "current", "upgrade_available", "ahead", "unsupported", "unknown") {
		invalidNodeQuery(w, r)
		return
	}
	nodes, hasMore, err := s.nodes.ListNodesInWorkspace(r.Context(), workspace(r), q, agentStates)
	if err != nil {
		s.logger.Error("list nodes failed", "error", err)
		writeProblem(w, r, http.StatusServiceUnavailable, "https://ocservia.dev/problems/database-unavailable", "Nodes unavailable", "node state could not be read")
		return
	}
	writeCursorPage(w, nodes, hasMore, func(node telemetry.Node) string {
		switch q.Sort {
		case "name":
			return node.ID + "~" + node.Name
		case "heartbeat":
			if node.LastHeartbeatAt != nil {
				return node.ID + "~" + node.LastHeartbeatAt.Format(time.RFC3339Nano)
			}
			return node.ID + "~"
		default:
			return node.ID
		}
	})
}

func validListText(value string, maxBytes int) bool {
	return len(value) <= maxBytes && utf8.ValidString(value) && !strings.ContainsRune(value, 0)
}

func parseNodeFilter(params url.Values, key string, into *[]string, allowed ...string) bool {
	if value := params.Get(key); value != "" {
		if len(value) > 128 {
			return false
		}
		for _, item := range strings.Split(value, ",") {
			if !slices.Contains(allowed, item) {
				return false
			}
			*into = append(*into, item)
		}
	}
	return true
}

func invalidNodeQuery(w http.ResponseWriter, r *http.Request) {
	writeProblem(w, r, http.StatusBadRequest, "https://ocservia.dev/problems/invalid-query", "Invalid query", "search, sort, filters, cursor or page_size are outside permitted bounds")
}

func (s *Server) fleetSummary(w http.ResponseWriter, r *http.Request) {
	if s.nodes == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "https://ocservia.dev/problems/telemetry-unavailable", "Telemetry unavailable", "the telemetry read model is unavailable")
		return
	}
	summary, err := s.nodes.FleetSummary(r.Context(), workspace(r))
	if err != nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "https://ocservia.dev/problems/database-unavailable", "Fleet summary unavailable", "fleet state could not be read")
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

func (s *Server) getNode(w http.ResponseWriter, r *http.Request) {
	id, ok := s.nodePathID(w, r)
	if !ok {
		return
	}
	node, err := s.nodes.GetNode(r.Context(), id)
	if errors.Is(err, database.ErrNotFound) {
		writeProblem(w, r, http.StatusNotFound, "https://ocservia.dev/problems/not-found", "Node not found", "the requested node does not exist")
		return
	}
	if err != nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "https://ocservia.dev/problems/database-unavailable", "Node unavailable", "node state could not be read")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, node)
}

func (s *Server) listNodeSessions(w http.ResponseWriter, r *http.Request) {
	id, ok := s.nodePathID(w, r)
	if !ok {
		return
	}
	params := r.URL.Query()
	limit, valid := pageSize(r, 50)
	q := telemetrystore.SessionQuery{After: params.Get("cursor"), Search: strings.TrimSpace(params.Get("q")), Sort: params.Get("sort"), Limit: limit}
	if q.Sort == "connected" && q.After != "" {
		stamp, after, found := strings.Cut(q.After, "~")
		var err error
		q.ConnectedAt, err = time.Parse(time.RFC3339Nano, stamp)
		q.After = after
		valid = valid && found && after != "" && err == nil
	}
	if !valid || !validListText(q.After, 256) || !validListText(q.Search, 256) || (q.Sort != "" && q.Sort != "id" && q.Sort != "connected") {
		invalidNodeQuery(w, r)
		return
	}
	items, hasMore, err := s.nodes.ListSessions(r.Context(), id, q)
	if err != nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "https://ocservia.dev/problems/database-unavailable", "Sessions unavailable", "session state could not be read")
		return
	}
	writeCursorPage(w, items, hasMore, func(item telemetrystore.ReadSession) string {
		if q.Sort == "connected" {
			return item.ConnectedAt.Format(time.RFC3339Nano) + "~" + item.ID
		}
		return item.ID
	})
}

func (s *Server) listNodeIPBans(w http.ResponseWriter, r *http.Request) {
	id, ok := s.nodePathID(w, r)
	if !ok {
		return
	}
	params := r.URL.Query()
	limit, valid := pageSize(r, 200)
	after, search := params.Get("cursor"), strings.TrimSpace(params.Get("q"))
	if after != "" {
		ip, err := netip.ParseAddr(after)
		valid = valid && err == nil && ip.Zone() == ""
	}
	if !valid || !validListText(search, 64) {
		invalidNodeQuery(w, r)
		return
	}
	items, hasMore, err := s.nodes.ListIPBans(r.Context(), id, after, search, limit)
	if err != nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "https://ocservia.dev/problems/database-unavailable", "IP bans unavailable", "IP ban state could not be read")
		return
	}
	writeCursorPage(w, items, hasMore, func(item telemetrystore.IPBan) string { return item.IP })
}

func (s *Server) listNodeTelemetry(w http.ResponseWriter, r *http.Request) {
	id, ok := s.nodePathID(w, r)
	if !ok {
		return
	}
	metric := r.URL.Query().Get("metric")
	resolution := r.URL.Query().Get("resolution")
	if resolution == "" {
		resolution = "5m"
	}
	params := r.URL.Query()
	since, sinceOK := optionalTimestamp(params.Get("since"))
	until, untilOK := optionalTimestamp(params.Get("until"))
	if !sinceOK || !untilOK {
		writeProblem(w, r, http.StatusBadRequest, "https://ocservia.dev/problems/invalid-query", "Invalid query", "since and until must be RFC 3339 timestamps")
		return
	}
	items, err := s.nodes.History(r.Context(), id, metric, resolution, since, until)
	if err != nil {
		switch {
		case errors.Is(err, telemetry.ErrInvalidMetric):
			writeProblem(w, r, http.StatusBadRequest, "https://ocservia.dev/problems/invalid-query", "Invalid query", "metric is invalid")
		case errors.Is(err, telemetry.ErrInvalidResolution):
			writeProblem(w, r, http.StatusBadRequest, "https://ocservia.dev/problems/invalid-query", "Invalid query", "resolution is invalid")
		case errors.Is(err, telemetry.ErrInvalidRange):
			writeProblem(w, r, http.StatusBadRequest, "https://ocservia.dev/problems/invalid-query", "Invalid query", "since must precede until by at most 366 days")
		default:
			s.logger.ErrorContext(r.Context(), "read telemetry history failed", "error", err)
			writeProblem(w, r, http.StatusServiceUnavailable, "https://ocservia.dev/problems/database-unavailable", "Telemetry unavailable", "telemetry history could not be read")
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "resolution": resolution})
}

func optionalTimestamp(text string) (time.Time, bool) {
	if text == "" {
		return time.Time{}, true
	}
	value, err := time.Parse(time.RFC3339Nano, text)
	return value, err == nil && !value.IsZero()
}

func (s *Server) nodePathID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	if s.nodes == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "https://ocservia.dev/problems/telemetry-unavailable", "Telemetry unavailable", "the telemetry read model is unavailable")
		return uuid.Nil, false
	}
	id, err := parseUUIDv7(r.PathValue("node_id"))
	if err != nil {
		writeProblem(w, r, http.StatusBadRequest, "https://ocservia.dev/problems/invalid-node-id", "Invalid node ID", "node_id must be a UUIDv7")
		return uuid.Nil, false
	}
	return id, true
}
