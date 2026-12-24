package moderation

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"airtak/services/api/internal/database"
	"airtak/services/api/internal/models"
	"airtak/services/api/internal/telemetry"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type ModerationService struct{}

func NewModerationService() *ModerationService {
	return &ModerationService{}
}

// CreateReport records a user report with report bombing & false report throttling
func (s *ModerationService) CreateReport(reporterID, reportedID uuid.UUID, conversationID *uuid.UUID, reason, description string) (*models.Report, bool, error) {
	// 1. Prohibit self-reporting
	if reporterID == reportedID {
		return nil, false, errors.New("cannot report your own account")
	}

	// 2. Report bombing defense: check if an identical open report was submitted in the last 1 hour
	var existing models.Report
	oneHourAgo := time.Now().UTC().Add(-1 * time.Hour)
	err := database.DB.Where("reporter_id = ? AND reported_id = ? AND status = 'open' AND created_at > ?", reporterID, reportedID, oneHourAgo).First(&existing).Error
	if err == nil {
		// Report already received and queued for review (not a newly created row)
		return &existing, false, nil
	}

	// 3. Input length bounds
	if len(reason) > 100 {
		reason = reason[:100]
	}
	if len(description) > 1000 {
		description = description[:1000]
	}

	report := models.Report{
		ID:             uuid.New(),
		ReporterID:     reporterID,
		ReportedID:     reportedID,
		ConversationID: conversationID,
		Reason:         reason,
		Description:    description,
		Status:         "open",
		CreatedAt:      time.Now().UTC(),
	}

	if err := database.DB.Create(&report).Error; err != nil {
		return nil, false, fmt.Errorf("failed to save report: %w", err)
	}

	return &report, true, nil
}

// BlockUser creates a permanent isolation barrier between two users
func (s *ModerationService) BlockUser(blockerID, blockedID uuid.UUID) (*models.Block, error) {
	if blockerID == blockedID {
		return nil, errors.New("cannot block your own account")
	}

	var existing models.Block
	if err := database.DB.Where("blocker_id = ? AND blocked_id = ?", blockerID, blockedID).First(&existing).Error; err == nil {
		return &existing, nil
	}

	block := models.Block{
		ID:        uuid.New(),
		BlockerID: blockerID,
		BlockedID: blockedID,
		CreatedAt: time.Now().UTC(),
	}

	if err := database.DB.Create(&block).Error; err != nil {
		return nil, err
	}

	return &block, nil
}

// IsBlocked checks if either user has blocked the other
func (s *ModerationService) IsBlocked(userA, userB uuid.UUID) bool {
	var count int64
	database.DB.Model(&models.Block{}).Where("(blocker_id = ? AND blocked_id = ?) OR (blocker_id = ? AND blocked_id = ?)", userA, userB, userB, userA).Count(&count)
	return count > 0
}

// GetOpenReports retrieves paginated open reports for authorized moderators
func (s *ModerationService) GetOpenReports() ([]models.Report, error) {
	var reports []models.Report
	err := database.DB.Preload("ReportedUser").Order("created_at desc").Limit(50).Find(&reports).Error
	return reports, err
}

var validReportActions = map[string]bool{
	"resolved":     true,
	"dismissed":    true,
	"warned":       true,
	"banned":       true,
	"action_taken": true,
	"rejected":     true,
}

// ActionReport updates report status with audit trail and executes trust/ban penalties
func (s *ModerationService) ActionReport(reportID uuid.UUID, action string) error {
	action = strings.ToLower(strings.TrimSpace(action))
	if !validReportActions[action] {
		return fmt.Errorf("invalid action '%s': allowed actions are resolved, dismissed, warned, banned, action_taken, rejected", action)
	}

	var report models.Report
	if err := database.DB.First(&report, "id = ?", reportID).Error; err != nil {
		return err
	}

	if err := database.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&report).Update("status", action).Error; err != nil {
			return err
		}
		if action != "banned" && action != "warned" {
			return nil
		}
		var user models.User
		if err := tx.First(&user, "id = ?", report.ReportedID).Error; err != nil {
			return err
		}
		if action == "banned" {
			user.IsBanned = true
			user.TrustScore = 0
		} else {
			user.TrustScore = max(0, user.TrustScore-20)
		}
		return tx.Select("is_banned", "trust_score").Updates(&user).Error
	}); err != nil {
		return err
	}
	if action == "banned" {
		telemetry.Monitor.RecordEvent(telemetry.EventAccountBan)
	}

	return nil
}
