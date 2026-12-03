package handlers

import (
	"database/sql"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"solusphere_backend/database"
	"solusphere_backend/models"
)

type channelRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	UserIDs     []int  `json:"user_ids"`
}

type channelMembersRequest struct {
	UserIDs []int `json:"user_ids"`
}

func channelError(c *gin.Context, err error) {
	var verr *models.ChannelValidationError
	switch {
	case errors.As(err, &verr):
		c.JSON(http.StatusBadRequest, gin.H{"error": verr.Msg})
	case errors.Is(err, models.ErrChannelNotFound), errors.Is(err, sql.ErrNoRows):
		c.JSON(http.StatusNotFound, gin.H{"error": "Channel not found"})
	case errors.Is(err, models.ErrChannelOwnerOnly):
		c.JSON(http.StatusForbidden, gin.H{"error": "Only the channel owner can do that"})
	case errors.Is(err, models.ErrInvalidReaction):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
	case errors.Is(err, models.ErrChannelFull),
		errors.Is(err, models.ErrChannelUnknownUser),
		errors.Is(err, models.ErrChannelNoPeople):
		c.JSON(http.StatusBadRequest, gin.H{"error": capitalize(err.Error())})
	default:
		log.Printf("channels: %v", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Channel request failed"})
	}
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func channelUser(c *gin.Context) (int, bool) {
	userID, ok := currentUserID(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Unauthorized"})
	}
	return userID, ok
}

func parseChannelParam(c *gin.Context, name string) (int, bool) {
	id, err := strconv.Atoi(c.Param(name))
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid " + strings.TrimSuffix(strings.ReplaceAll(name, "_", " "), " id")})
		return 0, false
	}
	return id, true
}

// ListChannels GET /api/channels: the channels I belong to, most recently active first.
func ListChannels(c *gin.Context) {
	userID, ok := channelUser(c)
	if !ok {
		return
	}
	setNoCacheHeaders(c)
	channels, err := models.ListChannels(database.DB, userID)
	if err != nil {
		if database.IsMissingTableError(err) {
			c.JSON(http.StatusOK, gin.H{"channels": []models.Channel{}})
			return
		}
		channelError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"channels": channels})
}

// CreateChannel POST /api/channels {"name","description","user_ids":[2,3]}
func CreateChannel(c *gin.Context) {
	userID, ok := channelUser(c)
	if !ok {
		return
	}
	var req channelRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid channel"})
		return
	}
	channel, err := models.CreateChannel(database.DB, userID, req.Name, req.Description, req.UserIDs)
	if err != nil {
		channelError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"channel": channel})
}

// GetChannel GET /api/channels/:channel_id: details and members.
func GetChannel(c *gin.Context) {
	userID, ok := channelUser(c)
	if !ok {
		return
	}
	channelID, ok := parseChannelParam(c, "channel_id")
	if !ok {
		return
	}
	setNoCacheHeaders(c)
	channel, err := models.GetChannel(database.DB, channelID, userID)
	if err != nil {
		channelError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"channel": channel})
}

// UpdateChannel PATCH /api/channels/:channel_id {"name","description"}: owner only.
func UpdateChannel(c *gin.Context) {
	userID, ok := channelUser(c)
	if !ok {
		return
	}
	channelID, ok := parseChannelParam(c, "channel_id")
	if !ok {
		return
	}
	var req channelRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid channel"})
		return
	}
	channel, err := models.UpdateChannel(database.DB, channelID, userID, req.Name, req.Description)
	if err != nil {
		channelError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"channel": channel})
}

// AddChannelMembers POST /api/channels/:channel_id/members {"user_ids":[4]}: any member.
func AddChannelMembers(c *gin.Context) {
	userID, ok := channelUser(c)
	if !ok {
		return
	}
	channelID, ok := parseChannelParam(c, "channel_id")
	if !ok {
		return
	}
	var req channelMembersRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request body"})
		return
	}
	channel, err := models.AddChannelMembers(database.DB, channelID, userID, req.UserIDs)
	if err != nil {
		channelError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"channel": channel})
}

// RemoveChannelMember DELETE /api/channels/:channel_id/members/:user_id: the owner removes
// someone, or a member removes themselves to leave.
func RemoveChannelMember(c *gin.Context) {
	userID, ok := channelUser(c)
	if !ok {
		return
	}
	channelID, ok := parseChannelParam(c, "channel_id")
	if !ok {
		return
	}
	targetID, ok := parseChannelParam(c, "user_id")
	if !ok {
		return
	}
	channel, err := models.RemoveChannelMember(database.DB, channelID, userID, targetID)
	if err != nil {
		channelError(c, err)
		return
	}
	if channel == nil {
		c.JSON(http.StatusOK, gin.H{"left": true})
		return
	}
	c.JSON(http.StatusOK, gin.H{"channel": channel})
}

// ListChannelMessages GET /api/channels/:channel_id/messages?after_id=&before_id=&limit=
func ListChannelMessages(c *gin.Context) {
	userID, ok := channelUser(c)
	if !ok {
		return
	}
	channelID, ok := parseChannelParam(c, "channel_id")
	if !ok {
		return
	}
	setNoCacheHeaders(c)
	afterID, _ := strconv.Atoi(c.Query("after_id"))
	beforeID, _ := strconv.Atoi(c.Query("before_id"))
	limit, _ := strconv.Atoi(c.Query("limit"))
	messages, err := models.ListChannelMessages(database.DB, channelID, userID, afterID, beforeID, limit)
	if err != nil {
		channelError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"messages": messages})
}

// SendChannelMessage POST /api/channels/:channel_id/messages: JSON {"message"} for text, or
// multipart (message_type image|voice, file, optional message) like direct chat.
func SendChannelMessage(c *gin.Context) {
	userID, ok := channelUser(c)
	if !ok {
		return
	}
	channelID, ok := parseChannelParam(c, "channel_id")
	if !ok {
		return
	}
	// Check membership before reading or uploading any file.
	if _, err := models.ChannelRole(database.DB, channelID, userID); err != nil {
		channelError(c, err)
		return
	}

	var message *models.ChannelMessage
	var err error
	contentType := strings.ToLower(strings.TrimSpace(c.GetHeader("Content-Type")))
	if strings.HasPrefix(contentType, "multipart/form-data") {
		messageType := strings.ToLower(strings.TrimSpace(c.PostForm("message_type")))
		file, header, ferr := c.Request.FormFile("file")
		if ferr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Attachment file is required"})
			return
		}
		defer file.Close()
		url, mime, uerr := uploadChatAttachment(userID, messageType, file, header.Filename, header.Size)
		if uerr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": uerr.Error()})
			return
		}
		message, err = models.CreateChannelMessage(database.DB, channelID, userID, messageType, c.PostForm("message"), url, mime)
	} else {
		var req directMessageRequest
		if berr := c.ShouldBindJSON(&req); berr != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request body"})
			return
		}
		message, err = models.CreateChannelMessage(database.DB, channelID, userID, models.DirectMessageTypeText, req.Message, "", "")
	}
	if err != nil {
		channelError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"message": message})
}

// ReactToChannelMessage POST /api/channels/:channel_id/messages/:message_id/reactions {"emoji"}
func ReactToChannelMessage(c *gin.Context) {
	userID, ok := channelUser(c)
	if !ok {
		return
	}
	messageID, ok := parseChannelParam(c, "message_id")
	if !ok {
		return
	}
	var req reactionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request body"})
		return
	}
	reactions, err := models.ToggleChannelReaction(database.DB, messageID, userID, req.Emoji)
	if err != nil {
		channelError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"message_id": messageID, "reactions": reactions})
}
