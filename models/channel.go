package models

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Team channels: group conversations with a member list. The creator owns the channel;
// any member can add people, only the owner can rename it or remove others, anyone can leave.
const (
	ChannelMaxMembers     = 200
	ChannelNameLimit      = 80
	ChannelDescLimit      = 500
	ChannelMessageLimit   = 4000
	ChannelRoleOwner      = "owner"
	ChannelRoleMember     = "member"
	ChannelMessageTypeSys = "system"
)

var (
	ErrChannelNotFound    = errors.New("channel not found")
	ErrChannelOwnerOnly   = errors.New("only the channel owner can do that")
	ErrChannelFull        = fmt.Errorf("a channel can have up to %d members", ChannelMaxMembers)
	ErrChannelUnknownUser = errors.New("one or more people were not found")
	ErrChannelNoPeople    = errors.New("choose at least one person to add")
)

type ChannelValidationError struct{ Msg string }

func (e *ChannelValidationError) Error() string { return e.Msg }

type ChannelMember struct {
	UserID     int        `json:"user_id"`
	Username   string     `json:"username"`
	Email      string     `json:"email"`
	ImageURL   string     `json:"image_url,omitempty"`
	Role       string     `json:"role"`
	IsOnline   bool       `json:"is_online"`
	LastSeenAt *time.Time `json:"last_seen_at,omitempty"`
	JoinedAt   time.Time  `json:"joined_at"`
}

type Channel struct {
	ID                int             `json:"id"`
	Name              string          `json:"name"`
	Description       string          `json:"description"`
	CreatedBy         int             `json:"created_by"`
	MyRole            string          `json:"my_role"`
	MemberCount       int             `json:"member_count"`
	UnreadCount       int             `json:"unread_count"`
	LatestMessage     string          `json:"latest_message"`
	LatestMessageType string          `json:"latest_message_type"`
	LatestSender      string          `json:"latest_sender"`
	LatestMessageAt   *time.Time      `json:"latest_message_at"`
	CreatedAt         time.Time       `json:"created_at"`
	Members           []ChannelMember `json:"members,omitempty"`
}

type ChannelMessage struct {
	ID             int               `json:"id"`
	ChannelID      int               `json:"channel_id"`
	SenderID       int               `json:"sender_id"`
	SenderUsername string            `json:"sender_username"`
	SenderImageURL string            `json:"sender_image_url,omitempty"`
	Message        string            `json:"message"`
	MessageType    string            `json:"message_type"`
	AttachmentURL  string            `json:"attachment_url,omitempty"`
	AttachmentMIME string            `json:"attachment_mime,omitempty"`
	CreatedAt      time.Time         `json:"created_at"`
	Reactions      []MessageReaction `json:"reactions"`
}

type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

type queryRower interface {
	QueryRow(query string, args ...any) *sql.Row
}

func CleanChannelName(name string) (string, error) {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		return "", &ChannelValidationError{Msg: "Give the channel a name."}
	}
	if utf8.RuneCountInString(name) > ChannelNameLimit {
		return "", &ChannelValidationError{Msg: fmt.Sprintf("The name must be %d characters or less.", ChannelNameLimit)}
	}
	return name, nil
}

func CleanChannelDescription(desc string) (string, error) {
	desc = strings.TrimSpace(desc)
	if utf8.RuneCountInString(desc) > ChannelDescLimit {
		return "", &ChannelValidationError{Msg: fmt.Sprintf("The description must be %d characters or less.", ChannelDescLimit)}
	}
	return desc, nil
}

func usernameOf(q queryRower, userID int) string {
	var name string
	if err := q.QueryRow(`SELECT username FROM users WHERE id = ?`, userID).Scan(&name); err != nil || name == "" {
		return "Someone"
	}
	return name
}

// joinNames gives "a", "a and b" or "a, b and c".
func joinNames(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	default:
		return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
	}
}

func insertSystemMessage(e execer, channelID, actorID int, text string) error {
	_, err := e.Exec(`
		INSERT INTO chat_channel_messages (channel_id, sender_id, message, message_type, created_at)
		VALUES (?, ?, ?, ?, NOW())`, channelID, actorID, text, ChannelMessageTypeSys)
	return err
}

// ChannelRole is the user's role in the channel, or ErrChannelNotFound when they are not a
// member (non-members cannot tell a private channel exists).
func ChannelRole(q queryRower, channelID, userID int) (string, error) {
	var role string
	err := q.QueryRow(`SELECT role FROM chat_channel_members WHERE channel_id = ? AND user_id = ?`, channelID, userID).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrChannelNotFound
	}
	return role, err
}

func usernamesFor(tx *sql.Tx, ids []int) ([]string, error) {
	names := make([]string, 0, len(ids))
	for _, id := range ids {
		var name string
		if err := tx.QueryRow(`SELECT username FROM users WHERE id = ?`, id).Scan(&name); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, ErrChannelUnknownUser
			}
			return nil, err
		}
		names = append(names, name)
	}
	return names, nil
}

func CreateChannel(db *sql.DB, ownerID int, name, description string, memberIDs []int) (*Channel, error) {
	name, err := CleanChannelName(name)
	if err != nil {
		return nil, err
	}
	description, err = CleanChannelDescription(description)
	if err != nil {
		return nil, err
	}
	people := uniquePositiveIDs(memberIDs, ownerID)
	if len(people)+1 > ChannelMaxMembers {
		return nil, ErrChannelFull
	}

	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	names, err := usernamesFor(tx, people)
	if err != nil {
		return nil, err
	}
	res, err := tx.Exec(`INSERT INTO chat_channels (name, description, created_by) VALUES (?, ?, ?)`,
		name, nullIfEmpty(description), ownerID)
	if err != nil {
		return nil, err
	}
	id64, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	channelID := int(id64)
	if _, err := tx.Exec(`INSERT INTO chat_channel_members (channel_id, user_id, role) VALUES (?, ?, ?)`,
		channelID, ownerID, ChannelRoleOwner); err != nil {
		return nil, err
	}
	for _, uid := range people {
		if _, err := tx.Exec(`INSERT INTO chat_channel_members (channel_id, user_id, role) VALUES (?, ?, ?)`,
			channelID, uid, ChannelRoleMember); err != nil {
			return nil, err
		}
	}
	owner := usernameOf(tx, ownerID)
	text := fmt.Sprintf("%s created the channel", owner)
	if len(names) > 0 {
		text = fmt.Sprintf("%s created the channel and added %s", owner, joinNames(names))
	}
	if err := insertSystemMessage(tx, channelID, ownerID, text); err != nil {
		return nil, err
	}
	// The creator has seen their own "created" note.
	if _, err := tx.Exec(`
		UPDATE chat_channel_members SET last_read_message_id = (SELECT MAX(id) FROM chat_channel_messages WHERE channel_id = ?)
		WHERE channel_id = ? AND user_id = ?`, channelID, channelID, ownerID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return GetChannel(db, channelID, ownerID)
}

func ListChannels(db *sql.DB, userID int) ([]Channel, error) {
	rows, err := db.Query(`
		SELECT c.id, c.name, COALESCE(c.description, ''), COALESCE(c.created_by, 0), m.role, c.created_at
		FROM chat_channels c
		INNER JOIN chat_channel_members m ON m.channel_id = c.id AND m.user_id = ?`, userID)
	if err != nil {
		return nil, err
	}
	channels := []Channel{}
	index := map[int]int{}
	for rows.Next() {
		var ch Channel
		if err := rows.Scan(&ch.ID, &ch.Name, &ch.Description, &ch.CreatedBy, &ch.MyRole, &ch.CreatedAt); err != nil {
			rows.Close()
			return nil, err
		}
		index[ch.ID] = len(channels)
		channels = append(channels, ch)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(channels) == 0 {
		return channels, nil
	}

	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(channels)), ",")
	ids := make([]any, 0, len(channels))
	for _, ch := range channels {
		ids = append(ids, ch.ID)
	}

	if err := scanPairs(db, `
		SELECT channel_id, COUNT(*) FROM chat_channel_members
		WHERE channel_id IN (`+placeholders+`) GROUP BY channel_id`, ids, func(id, n int) {
		channels[index[id]].MemberCount = n
	}); err != nil {
		return nil, err
	}
	if err := scanPairs(db, `
		SELECT msg.channel_id, COUNT(*)
		FROM chat_channel_messages msg
		INNER JOIN chat_channel_members mem ON mem.channel_id = msg.channel_id AND mem.user_id = ?
		WHERE msg.id > mem.last_read_message_id AND (msg.sender_id IS NULL OR msg.sender_id <> ?)
		GROUP BY msg.channel_id`, []any{userID, userID}, func(id, n int) {
		if i, ok := index[id]; ok {
			channels[i].UnreadCount = n
		}
	}); err != nil {
		return nil, err
	}

	latest, err := db.Query(`
		SELECT msg.channel_id, COALESCE(msg.message, ''), msg.message_type, COALESCE(u.username, ''), msg.created_at
		FROM chat_channel_messages msg
		LEFT JOIN users u ON u.id = msg.sender_id
		WHERE msg.id IN (
			SELECT MAX(id) FROM chat_channel_messages WHERE channel_id IN (`+placeholders+`) GROUP BY channel_id
		)`, ids...)
	if err != nil {
		return nil, err
	}
	defer latest.Close()
	for latest.Next() {
		var channelID int
		var text, kind, sender string
		var at time.Time
		if err := latest.Scan(&channelID, &text, &kind, &sender, &at); err != nil {
			return nil, err
		}
		if i, ok := index[channelID]; ok {
			ch := &channels[i]
			ch.LatestMessage = channelPreview(text, kind)
			ch.LatestMessageType = kind
			ch.LatestSender = sender
			when := at
			ch.LatestMessageAt = &when
		}
	}
	if err := latest.Err(); err != nil {
		return nil, err
	}

	sort.SliceStable(channels, func(a, b int) bool {
		return channelActivity(channels[a]).After(channelActivity(channels[b]))
	})
	return channels, nil
}

func channelActivity(ch Channel) time.Time {
	if ch.LatestMessageAt != nil {
		return *ch.LatestMessageAt
	}
	return ch.CreatedAt
}

func channelPreview(text, kind string) string {
	switch kind {
	case DirectMessageTypeImage:
		if text == "" {
			return "Photo"
		}
	case DirectMessageTypeVoice:
		if text == "" {
			return "Voice note"
		}
	}
	return text
}

func scanPairs(db *sql.DB, query string, args []any, fn func(int, int)) error {
	rows, err := db.Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var a, b int
		if err := rows.Scan(&a, &b); err != nil {
			return err
		}
		fn(a, b)
	}
	return rows.Err()
}

// GetChannel returns the channel with its members, for a member of it.
func GetChannel(db *sql.DB, channelID, userID int) (*Channel, error) {
	role, err := ChannelRole(db, channelID, userID)
	if err != nil {
		return nil, err
	}
	ch := &Channel{MyRole: role, Members: []ChannelMember{}}
	err = db.QueryRow(`
		SELECT id, name, COALESCE(description, ''), COALESCE(created_by, 0), created_at
		FROM chat_channels WHERE id = ?`, channelID).
		Scan(&ch.ID, &ch.Name, &ch.Description, &ch.CreatedBy, &ch.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrChannelNotFound
	}
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(`
		SELECT u.id, u.username, u.email, COALESCE(u.profile_photo_url, ''), m.role, m.joined_at,
		       `+presenceSelectExpr("p")+`
		FROM chat_channel_members m
		INNER JOIN users u ON u.id = m.user_id
		LEFT JOIN user_presence p ON p.user_id = u.id
		WHERE m.channel_id = ?
		ORDER BY m.role = 'owner' DESC, u.username ASC`, channelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var member ChannelMember
		var isOnlineRaw int
		var lastSeen sql.NullTime
		if err := rows.Scan(&member.UserID, &member.Username, &member.Email, &member.ImageURL, &member.Role, &member.JoinedAt,
			&isOnlineRaw, &lastSeen); err != nil {
			return nil, err
		}
		scanPresenceFields(&member.IsOnline, &member.LastSeenAt, isOnlineRaw, lastSeen)
		member.ImageURL = ProfilePhotoForClient(member.ImageURL)
		ch.Members = append(ch.Members, member)
	}
	ch.MemberCount = len(ch.Members)
	return ch, rows.Err()
}

func UpdateChannel(db *sql.DB, channelID, userID int, name, description string) (*Channel, error) {
	role, err := ChannelRole(db, channelID, userID)
	if err != nil {
		return nil, err
	}
	if role != ChannelRoleOwner {
		return nil, ErrChannelOwnerOnly
	}
	name, err = CleanChannelName(name)
	if err != nil {
		return nil, err
	}
	description, err = CleanChannelDescription(description)
	if err != nil {
		return nil, err
	}
	var oldName string
	if err := db.QueryRow(`SELECT name FROM chat_channels WHERE id = ?`, channelID).Scan(&oldName); err != nil {
		return nil, err
	}
	if _, err := db.Exec(`UPDATE chat_channels SET name = ?, description = ? WHERE id = ?`,
		name, nullIfEmpty(description), channelID); err != nil {
		return nil, err
	}
	if oldName != name {
		_ = insertSystemMessage(db, channelID, userID, fmt.Sprintf("%s renamed the channel to %s", usernameOf(db, userID), name))
	}
	return GetChannel(db, channelID, userID)
}

// AddChannelMembers lets any member add people. People already in the channel are skipped.
func AddChannelMembers(db *sql.DB, channelID, actorID int, userIDs []int) (*Channel, error) {
	if _, err := ChannelRole(db, channelID, actorID); err != nil {
		return nil, err
	}
	people := uniquePositiveIDs(userIDs, actorID)
	if len(people) == 0 {
		return nil, ErrChannelNoPeople
	}

	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	added := []int{}
	for _, uid := range people {
		if _, err := ChannelRole(tx, channelID, uid); err == nil {
			continue
		} else if !errors.Is(err, ErrChannelNotFound) {
			return nil, err
		}
		added = append(added, uid)
	}
	if len(added) == 0 {
		return GetChannel(db, channelID, actorID)
	}
	var count int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM chat_channel_members WHERE channel_id = ?`, channelID).Scan(&count); err != nil {
		return nil, err
	}
	if count+len(added) > ChannelMaxMembers {
		return nil, ErrChannelFull
	}
	names, err := usernamesFor(tx, added)
	if err != nil {
		return nil, err
	}
	// New members start reading from now, not from the channel's whole history being unread.
	var lastID int
	if err := tx.QueryRow(`SELECT COALESCE(MAX(id), 0) FROM chat_channel_messages WHERE channel_id = ?`, channelID).Scan(&lastID); err != nil {
		return nil, err
	}
	for _, uid := range added {
		if _, err := tx.Exec(`
			INSERT INTO chat_channel_members (channel_id, user_id, role, last_read_message_id) VALUES (?, ?, ?, ?)`,
			channelID, uid, ChannelRoleMember, lastID); err != nil {
			return nil, err
		}
	}
	if err := insertSystemMessage(tx, channelID, actorID,
		fmt.Sprintf("%s added %s", usernameOf(tx, actorID), joinNames(names))); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return GetChannel(db, channelID, actorID)
}

// RemoveChannelMember removes someone (owner only) or lets a member leave (actor == target).
// When the owner leaves, the longest-standing member becomes owner; an empty channel is deleted.
// Returns the channel as the actor now sees it, or nil when they are no longer in it.
func RemoveChannelMember(db *sql.DB, channelID, actorID, targetID int) (*Channel, error) {
	actorRole, err := ChannelRole(db, channelID, actorID)
	if err != nil {
		return nil, err
	}
	leaving := actorID == targetID
	if !leaving && actorRole != ChannelRoleOwner {
		return nil, ErrChannelOwnerOnly
	}
	targetRole, err := ChannelRole(db, channelID, targetID)
	if err != nil {
		return nil, err
	}

	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	actorName := usernameOf(tx, actorID)
	targetName := usernameOf(tx, targetID)
	if _, err := tx.Exec(`DELETE FROM chat_channel_members WHERE channel_id = ? AND user_id = ?`, channelID, targetID); err != nil {
		return nil, err
	}
	var remaining int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM chat_channel_members WHERE channel_id = ?`, channelID).Scan(&remaining); err != nil {
		return nil, err
	}
	if remaining == 0 {
		if _, err := tx.Exec(`DELETE FROM chat_channels WHERE id = ?`, channelID); err != nil {
			return nil, err
		}
		return nil, tx.Commit()
	}
	text := fmt.Sprintf("%s removed %s", actorName, targetName)
	if leaving {
		text = fmt.Sprintf("%s left the channel", actorName)
	}
	if err := insertSystemMessage(tx, channelID, actorID, text); err != nil {
		return nil, err
	}
	if targetRole == ChannelRoleOwner {
		var heirID int
		if err := tx.QueryRow(`
			SELECT user_id FROM chat_channel_members WHERE channel_id = ?
			ORDER BY joined_at ASC, user_id ASC LIMIT 1`, channelID).Scan(&heirID); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(`UPDATE chat_channel_members SET role = ? WHERE channel_id = ? AND user_id = ?`,
			ChannelRoleOwner, channelID, heirID); err != nil {
			return nil, err
		}
		if err := insertSystemMessage(tx, channelID, heirID,
			fmt.Sprintf("%s is now the channel owner", usernameOf(tx, heirID))); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if leaving {
		return nil, nil
	}
	return GetChannel(db, channelID, actorID)
}

func channelMessageSelect() string {
	return `
		SELECT msg.id, msg.channel_id, COALESCE(msg.sender_id, 0), COALESCE(u.username, 'Former member'),
		       COALESCE(u.profile_photo_url, ''), COALESCE(msg.message, ''), msg.message_type,
		       COALESCE(msg.attachment_url, ''), COALESCE(msg.attachment_mime, ''), msg.created_at
		FROM chat_channel_messages msg
		LEFT JOIN users u ON u.id = msg.sender_id`
}

func scanChannelMessage(scanner interface{ Scan(dest ...any) error }) (*ChannelMessage, error) {
	m := &ChannelMessage{Reactions: []MessageReaction{}}
	if err := scanner.Scan(&m.ID, &m.ChannelID, &m.SenderID, &m.SenderUsername, &m.SenderImageURL, &m.Message,
		&m.MessageType, &m.AttachmentURL, &m.AttachmentMIME, &m.CreatedAt); err != nil {
		return nil, err
	}
	if strings.TrimSpace(m.AttachmentURL) != "" {
		m.AttachmentURL = ClientAccessiblePhotoURL(m.AttachmentURL)
	}
	m.SenderImageURL = ProfilePhotoForClient(m.SenderImageURL)
	return m, nil
}

// ListChannelMessages returns messages oldest first. With afterID it returns only newer ones
// (for polling); with beforeID an older page. Without beforeID the channel is marked read.
func ListChannelMessages(db *sql.DB, channelID, userID, afterID, beforeID, limit int) ([]ChannelMessage, error) {
	if _, err := ChannelRole(db, channelID, userID); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	var rows *sql.Rows
	var err error
	switch {
	case afterID > 0:
		rows, err = db.Query(channelMessageSelect()+`
			WHERE msg.channel_id = ? AND msg.id > ? ORDER BY msg.id ASC LIMIT ?`, channelID, afterID, limit)
	case beforeID > 0:
		rows, err = db.Query(channelMessageSelect()+`
			WHERE msg.channel_id = ? AND msg.id < ? ORDER BY msg.id DESC LIMIT ?`, channelID, beforeID, limit)
	default:
		rows, err = db.Query(channelMessageSelect()+`
			WHERE msg.channel_id = ? ORDER BY msg.id DESC LIMIT ?`, channelID, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	messages := []ChannelMessage{}
	for rows.Next() {
		m, err := scanChannelMessage(rows)
		if err != nil {
			return nil, err
		}
		messages = append(messages, *m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if afterID <= 0 {
		for i, j := 0, len(messages)-1; i < j; i, j = i+1, j-1 {
			messages[i], messages[j] = messages[j], messages[i]
		}
	}
	if err := attachChannelReactions(db, messages); err != nil {
		return nil, err
	}
	if beforeID <= 0 && len(messages) > 0 {
		if err := MarkChannelRead(db, channelID, userID, messages[len(messages)-1].ID); err != nil {
			return nil, err
		}
	}
	return messages, nil
}

func MarkChannelRead(db *sql.DB, channelID, userID, messageID int) error {
	_, err := db.Exec(`
		UPDATE chat_channel_members SET last_read_message_id = ?
		WHERE channel_id = ? AND user_id = ? AND last_read_message_id < ?`, messageID, channelID, userID, messageID)
	return err
}

func CreateChannelMessage(db *sql.DB, channelID, senderID int, messageType, message, attachmentURL, attachmentMIME string) (*ChannelMessage, error) {
	if _, err := ChannelRole(db, channelID, senderID); err != nil {
		return nil, err
	}
	message = strings.TrimSpace(message)
	switch messageType {
	case "", DirectMessageTypeText:
		messageType = DirectMessageTypeText
		if message == "" {
			return nil, &ChannelValidationError{Msg: "Message is required"}
		}
	case DirectMessageTypeImage, DirectMessageTypeVoice:
		if attachmentURL == "" {
			return nil, &ChannelValidationError{Msg: "Attachment file is required"}
		}
	default:
		return nil, &ChannelValidationError{Msg: "Unknown message type"}
	}
	if utf8.RuneCountInString(message) > ChannelMessageLimit {
		return nil, &ChannelValidationError{Msg: fmt.Sprintf("Message must be %d characters or fewer", ChannelMessageLimit)}
	}
	res, err := db.Exec(`
		INSERT INTO chat_channel_messages (channel_id, sender_id, message, message_type, attachment_url, attachment_mime, created_at)
		VALUES (?, ?, ?, ?, ?, ?, NOW())`,
		channelID, senderID, nullIfEmpty(message), messageType, nullIfEmpty(attachmentURL), nullIfEmpty(attachmentMIME))
	if err != nil {
		return nil, err
	}
	id64, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	_ = MarkChannelRead(db, channelID, senderID, int(id64))
	m, err := scanChannelMessage(db.QueryRow(channelMessageSelect()+` WHERE msg.id = ?`, id64))
	if err != nil {
		return nil, err
	}
	return m, nil
}

// ToggleChannelReaction works like direct-message reactions, for members of the message's channel.
func ToggleChannelReaction(db *sql.DB, messageID, userID int, emoji string) ([]MessageReaction, error) {
	emoji = strings.TrimSpace(emoji)
	if !ValidReactionEmoji(emoji) {
		return nil, ErrInvalidReaction
	}
	var channelID int
	var kind string
	err := db.QueryRow(`SELECT channel_id, message_type FROM chat_channel_messages WHERE id = ?`, messageID).Scan(&channelID, &kind)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrChannelNotFound
	}
	if err != nil {
		return nil, err
	}
	if _, err := ChannelRole(db, channelID, userID); err != nil {
		return nil, err
	}
	if kind == ChannelMessageTypeSys {
		return nil, &ChannelValidationError{Msg: "You can't react to this note"}
	}
	var current sql.NullString
	err = db.QueryRow(`SELECT emoji FROM chat_channel_reactions WHERE message_id = ? AND user_id = ?`, messageID, userID).Scan(&current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if current.Valid && current.String == emoji {
		_, err = db.Exec(`DELETE FROM chat_channel_reactions WHERE message_id = ? AND user_id = ?`, messageID, userID)
	} else if current.Valid {
		_, err = db.Exec(`UPDATE chat_channel_reactions SET emoji = ?, created_at = NOW() WHERE message_id = ? AND user_id = ?`,
			emoji, messageID, userID)
	} else {
		_, err = db.Exec(`INSERT INTO chat_channel_reactions (message_id, user_id, emoji, created_at) VALUES (?, ?, ?, NOW())`,
			messageID, userID, emoji)
	}
	if err != nil {
		return nil, err
	}
	messages := []ChannelMessage{{ID: messageID}}
	if err := attachChannelReactions(db, messages); err != nil {
		return nil, err
	}
	return messages[0].Reactions, nil
}

func attachChannelReactions(db *sql.DB, messages []ChannelMessage) error {
	if len(messages) == 0 {
		return nil
	}
	index := make(map[int]int, len(messages))
	args := make([]any, 0, len(messages))
	for i := range messages {
		messages[i].Reactions = []MessageReaction{}
		index[messages[i].ID] = i
		args = append(args, messages[i].ID)
	}
	rows, err := db.Query(`
		SELECT r.message_id, r.user_id, u.username, r.emoji
		FROM chat_channel_reactions r
		INNER JOIN users u ON u.id = r.user_id
		WHERE r.message_id IN (`+strings.TrimSuffix(strings.Repeat("?,", len(args)), ",")+`)
		ORDER BY r.created_at ASC`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var messageID int
		var reaction MessageReaction
		if err := rows.Scan(&messageID, &reaction.UserID, &reaction.Username, &reaction.Emoji); err != nil {
			return err
		}
		if i, ok := index[messageID]; ok {
			messages[i].Reactions = append(messages[i].Reactions, reaction)
		}
	}
	return rows.Err()
}

// CountUnreadChannelMessages totals unread channel messages for the chat badge.
func CountUnreadChannelMessages(db *sql.DB, userID int) (int, error) {
	var n int
	err := db.QueryRow(`
		SELECT COUNT(*)
		FROM chat_channel_messages msg
		INNER JOIN chat_channel_members mem ON mem.channel_id = msg.channel_id AND mem.user_id = ?
		WHERE msg.id > mem.last_read_message_id AND (msg.sender_id IS NULL OR msg.sender_id <> ?)`, userID, userID).Scan(&n)
	return n, err
}
