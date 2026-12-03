package models

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const userSelectColumns = `id, username, email, COALESCE(phone_number, ''), password, COALESCE(auth_provider, 'local'), role, birth_date, COALESCE(is_disabled, 0), created_at`

type User struct {
	ID           int       `json:"id"`
	Username     string    `json:"username"`
	Email        string    `json:"email"`
	PhoneNumber  string    `json:"phone_number,omitempty"`
	Password     string    `json:"-"`
	AuthProvider string    `json:"auth_provider"`
	Role         string    `json:"role"`
	BirthDate    string    `json:"birth_date,omitempty"`
	IsDisabled   bool      `json:"is_disabled"`
	CreatedAt    time.Time `json:"created_at"`
}

// LoginRequest signs in with a username or an email. The value is sent in
// "email" (kept for older clients and the sign-in limiter) or "username".
type LoginRequest struct {
	Email    string `json:"email"`
	Username string `json:"username"`
	Password string `json:"password" binding:"required"`
}

// Identifier is the username or email the person typed.
func (r LoginRequest) Identifier() string {
	if value := strings.TrimSpace(r.Email); value != "" {
		return value
	}
	return strings.TrimSpace(r.Username)
}

type RegisterRequest struct {
	Username    string `json:"username" binding:"required"`
	Email       string `json:"email" binding:"required,email"`
	PhoneNumber string `json:"phone_number"`
	BirthDate   string `json:"birth_date" binding:"required"`
	Password    string `json:"password" binding:"required,min=8"`
}

func (u *User) HashPassword() error {
	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(u.Password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	u.Password = string(hashedPassword)
	return nil
}

func (u *User) CheckPassword(password string) error {
	return bcrypt.CompareHashAndPassword([]byte(u.Password), []byte(password))
}

func scanUser(row interface{ Scan(...any) error }) (*User, error) {
	var birth sql.NullTime
	user := &User{}
	err := row.Scan(
		&user.ID,
		&user.Username,
		&user.Email,
		&user.PhoneNumber,
		&user.Password,
		&user.AuthProvider,
		&user.Role,
		&birth,
		&user.IsDisabled,
		&user.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	if birth.Valid {
		user.BirthDate = birth.Time.Format("2006-01-02")
	}
	return user, nil
}

func GetUserByUsername(db *sql.DB, username string) (*User, error) {
	return scanUser(db.QueryRow("SELECT "+userSelectColumns+" FROM users WHERE username = ?", username))
}

func GetUserByEmail(db *sql.DB, email string) (*User, error) {
	return scanUser(db.QueryRow("SELECT "+userSelectColumns+" FROM users WHERE email = ?", email))
}

// GetUserByLogin finds the account for a sign-in name: an email match wins,
// then an exact username, then a username that differs only in letter case
// (used only when exactly one account matches).
func GetUserByLogin(db *sql.DB, identifier string) (*User, error) {
	identifier = strings.TrimSpace(identifier)
	if identifier == "" {
		return nil, sql.ErrNoRows
	}
	if strings.Contains(identifier, "@") {
		if user, err := GetUserByEmail(db, strings.ToLower(identifier)); err == nil {
			return user, nil
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	user, err := GetUserByUsername(db, identifier)
	if err == nil || !errors.Is(err, sql.ErrNoRows) {
		return user, err
	}
	var ids []int
	rows, err := db.Query("SELECT id FROM users WHERE LOWER(username) = LOWER(?) LIMIT 2", identifier)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) != 1 {
		return nil, sql.ErrNoRows
	}
	return GetUserByID(db, ids[0])
}

func CreateUser(db *sql.DB, user *User) error {
	log.Printf("CreateUser called")
	log.Printf("   DB pointer: %p", db)

	if db == nil {
		log.Printf("CreateUser: db is nil")
		return fmt.Errorf("database connection is nil")
	}

	if err := db.Ping(); err != nil {
		log.Printf("CreateUser: Ping failed: %v", err)
		return fmt.Errorf("database ping failed: %v", err)
	}

	if user.AuthProvider == "" {
		user.AuthProvider = "local"
	}

	query := "INSERT INTO users (username, email, phone_number, password, auth_provider, birth_date) VALUES (?, ?, ?, ?, ?, ?)"
	log.Printf("Executing query: %s", query)

	var birthDate interface{}
	if strings.TrimSpace(user.BirthDate) != "" {
		birthDate = user.BirthDate
	}
	result, err := db.Exec(query, user.Username, user.Email, user.PhoneNumber, user.Password, user.AuthProvider, birthDate)
	if err != nil {
		log.Printf("CreateUser: Exec error: %v", err)
		return err
	}

	id, err := result.LastInsertId()
	if err != nil {
		log.Printf("CreateUser: LastInsertId error: %v", err)
		return err
	}
	user.ID = int(id)
	log.Printf("CreateUser: Success. User ID: %d", user.ID)
	return nil
}

func UpdateUserPassword(db *sql.DB, userID int, newPassword string) error {
	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return err
	}

	_, err = db.Exec("UPDATE users SET password = ? WHERE id = ?", string(hashedPassword), userID)
	return err
}

func ListUsers(db *sql.DB) ([]User, error) {
	rows, err := db.Query(`
		SELECT ` + userSelectColumns + `
		FROM users
		ORDER BY created_at DESC, id DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	users := make([]User, 0)
	for rows.Next() {
		user, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		users = append(users, *user)
	}
	return users, rows.Err()
}

func SetUserBirthDate(db *sql.DB, userID int, birthDate string) (*User, error) {
	parsed, err := ParseBirthDate(birthDate)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(`UPDATE users SET birth_date = ? WHERE id = ?`, parsed.Format("2006-01-02"), userID); err != nil {
		return nil, err
	}
	return GetUserByID(db, userID)
}

func SetUserDisabled(db *sql.DB, userID int, disabled bool) (*User, error) {
	result, err := db.Exec(`UPDATE users SET is_disabled = ? WHERE id = ?`, disabled, userID)
	if err != nil {
		return nil, err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return nil, err
	}
	if rows == 0 {
		return nil, sql.ErrNoRows
	}
	return GetUserByID(db, userID)
}

func IsUserDisabled(db *sql.DB, userID int) (bool, error) {
	var disabled bool
	err := db.QueryRow(`SELECT COALESCE(is_disabled, 0) FROM users WHERE id = ?`, userID).Scan(&disabled)
	if err != nil {
		return false, err
	}
	return disabled, nil
}

func UpdateUserProfile(db *sql.DB, userID int, username, email, phoneNumber, role string) (*User, error) {
	role = strings.TrimSpace(strings.ToLower(role))
	if role != "" && role != RoleUser && role != RoleAdmin {
		return nil, fmt.Errorf("role must be user or admin")
	}
	if _, err := GetUserByID(db, userID); err != nil {
		return nil, err
	}

	_, err := db.Exec(`
		UPDATE users
		SET username = COALESCE(NULLIF(?, ''), username),
		    email = COALESCE(NULLIF(?, ''), email),
		    phone_number = ?,
		    role = COALESCE(NULLIF(?, ''), role)
		WHERE id = ?
	`, strings.TrimSpace(username), strings.TrimSpace(strings.ToLower(email)), strings.TrimSpace(phoneNumber), role, userID)
	if err != nil {
		return nil, err
	}
	return GetUserByID(db, userID)
}

func DeleteUser(db *sql.DB, userID int) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	queries := []string{
		"DELETE m FROM event_chat_messages m INNER JOIN events e ON e.id = m.event_id WHERE e.admin_user_id = ?",
		"DELETE p FROM event_participants p INNER JOIN events e ON e.id = p.event_id WHERE e.admin_user_id = ?",
		"DELETE FROM events WHERE admin_user_id = ?",
		"DELETE FROM event_chat_messages WHERE sender_id = ?",
		"DELETE FROM event_participants WHERE user_id = ?",
		"DELETE FROM direct_messages WHERE sender_id = ? OR receiver_id = ?",
		"DELETE FROM help_desk_tickets WHERE user_id = ?",
		"DELETE FROM file_uploads WHERE user_id = ?",
		"DELETE FROM user_faces WHERE user_id = ?",
		"DELETE FROM password_reset_codes WHERE user_id = ?",
	}
	for _, query := range queries {
		if strings.Contains(query, " OR receiver_id") {
			if _, err := tx.Exec(query, userID, userID); err != nil {
				return err
			}
			continue
		}
		if _, err := tx.Exec(query, userID); err != nil {
			return err
		}
	}

	result, err := tx.Exec("DELETE FROM users WHERE id = ?", userID)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return sql.ErrNoRows
	}
	return tx.Commit()
}
