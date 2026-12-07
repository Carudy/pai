package session

// A solo session's own board.
//
// The board exists so work outlives one activation; a chat session working through
// several threads needs the same anchor, but it belongs to no team. Rather than
// teach every team consumer about a second kind of scope (mail, the escalation
// sweep, and the delete guard all resolve a session's group and would start seeing
// a phantom team), a personal board is a real group row with a reserved name:
// hidden from Groups() and from GroupBySession(), created lazily on first use and
// reachable only through PersonalGroupID.

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// personalGroupPrefix marks a board that belongs to one session. The session id
// follows it, so a personal board is findable from the id alone and cannot collide
// with an operator-chosen name (those are validated and cannot contain "~-").
const personalGroupPrefix = "~-"

// PersonalGroupID returns the board a solo session works against, creating it the
// first time. It is idempotent and safe to call from any path that may not have a
// group: a session in a real group gets its team's board instead, so the caller
// never has to distinguish "my team" from "just me".
func (s *sqliteStore) PersonalGroupID(sessionID string) (string, error) {
	if strings.TrimSpace(sessionID) == "" {
		return "", errors.New("a personal board needs a session id")
	}
	// A real group wins: the session's work belongs to the team's board.
	var existing string
	err := s.db.QueryRow(`SELECT m.group_id FROM group_members m JOIN groups g ON g.id = m.group_id
WHERE m.session_id = ? AND g.name NOT LIKE '~-%'`, sessionID).Scan(&existing)
	if err == nil {
		return existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}

	id := personalGroupName(sessionID)
	now := time.Now().Unix()
	// INSERT OR IGNORE keeps two concurrent first uses from racing; the row is the
	// only state, so nothing else has to be created up front.
	if _, err := s.db.Exec(`INSERT OR IGNORE INTO groups (id, name, goal, lead_id, max_members, created_at)
VALUES (?, ?, '', '', 1, ?)`, id, id, now); err != nil {
		return "", fmt.Errorf("create personal board: %w", err)
	}
	if _, err := s.db.Exec(`INSERT OR IGNORE INTO group_members (group_id, session_id, joined_at)
VALUES (?, ?, ?)`, id, sessionID, now); err != nil {
		return "", fmt.Errorf("join personal board: %w", err)
	}
	return id, nil
}

// isPersonalGroup reports whether a group row is a personal board. The check is on
// the name, which is derived from the id, so it needs no extra column.
func isPersonalGroup(id, name string) bool {
	return strings.HasPrefix(name, personalGroupPrefix) || strings.HasPrefix(id, personalGroupPrefix)
}

// personalGroupName is the name a personal board is stored under. The id and the
// name are the same string, so the hidden-row check needs no extra column.
func personalGroupName(sessionID string) string { return personalGroupPrefix + sessionID }
