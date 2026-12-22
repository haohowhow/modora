package release

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"modora.local/server/internal/notify"
)

const notificationsSettingKey = "notifications_config_enc"

func (s *Service) loadNotificationConfig(ctx context.Context) (notify.Config, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value_json FROM settings WHERE key = ?`, notificationsSettingKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return notify.Config{Enabled: false, Events: []string{}}, nil
	}
	if err != nil {
		return notify.Config{}, fmt.Errorf("load notification config: %w", err)
	}
	var envelope struct {
		Ciphertext []byte `json:"ciphertext"`
	}
	if err := json.Unmarshal([]byte(raw), &envelope); err != nil || len(envelope.Ciphertext) == 0 {
		return notify.Config{Enabled: false, Events: []string{}}, nil
	}
	plain, err := s.decrypt(envelope.Ciphertext)
	if err != nil {
		return notify.Config{}, fmt.Errorf("decrypt notification config: %w", err)
	}
	var cfg notify.Config
	if err := json.Unmarshal(plain, &cfg); err != nil {
		return notify.Config{}, fmt.Errorf("decode notification config: %w", err)
	}
	if cfg.Events == nil {
		cfg.Events = []string{}
	}
	return cfg, nil
}

// GetNotificationConfig returns masked notification settings.
func (s *Service) GetNotificationConfig(ctx context.Context) (NotificationConfigView, error) {
	cfg, err := s.loadNotificationConfig(ctx)
	if err != nil {
		return NotificationConfigView{}, internalError(err)
	}
	return maskNotificationConfig(cfg), nil
}

func maskNotificationConfig(cfg notify.Config) NotificationConfigView {
	events := cfg.Events
	if events == nil {
		events = []string{}
	}
	return NotificationConfigView{
		Enabled:           cfg.Enabled,
		BarkURL:           notify.MaskURL(cfg.BarkURL),
		BarkConfigured:    strings.TrimSpace(cfg.BarkURL) != "",
		WebhookURL:        notify.MaskURL(cfg.WebhookURL),
		WebhookConfigured: strings.TrimSpace(cfg.WebhookURL) != "",
		Events:            events,
	}
}

func resolveNotificationURL(incoming *string, existing string) (string, error) {
	if incoming == nil {
		return existing, nil
	}
	trimmed := strings.TrimSpace(*incoming)
	if trimmed == "" {
		return "", nil
	}
	if existing != "" && (trimmed == notify.MaskURL(existing) || strings.Contains(trimmed, "••••••")) {
		return existing, nil
	}
	if err := notify.ValidateURL(trimmed); err != nil {
		return "", err
	}
	return trimmed, nil
}

// UpdateNotificationConfig validates, encrypts, and stores notification settings.
func (s *Service) UpdateNotificationConfig(ctx context.Context, actor string, req UpdateNotificationConfigRequest) (NotificationConfigView, error) {
	existing, err := s.loadNotificationConfig(ctx)
	if err != nil {
		return NotificationConfigView{}, internalError(err)
	}
	barkURL, err := resolveNotificationURL(req.BarkURL, existing.BarkURL)
	if err != nil {
		return NotificationConfigView{}, badRequest("INVALID_NOTIFICATION_URL", "Bark 地址无效："+err.Error())
	}
	webhookURL, err := resolveNotificationURL(req.WebhookURL, existing.WebhookURL)
	if err != nil {
		return NotificationConfigView{}, badRequest("INVALID_NOTIFICATION_URL", "Webhook 地址无效："+err.Error())
	}

	events := make([]string, 0, len(req.Events))
	seen := make(map[string]bool)
	for _, ev := range req.Events {
		ev = strings.TrimSpace(ev)
		if !notify.IsValidEvent(ev) {
			return NotificationConfigView{}, badRequest("INVALID_NOTIFICATION_EVENT", "不支持的通知事件："+ev)
		}
		if !seen[ev] {
			seen[ev] = true
			events = append(events, ev)
		}
	}

	next := notify.Config{
		Enabled:    req.Enabled,
		BarkURL:    barkURL,
		WebhookURL: webhookURL,
		Events:     events,
	}
	plain, err := json.Marshal(next)
	if err != nil {
		return NotificationConfigView{}, internalError(err)
	}
	ciphertext, err := s.encrypt(plain)
	if err != nil {
		return NotificationConfigView{}, internalError(err)
	}
	envelope, _ := json.Marshal(map[string]any{"ciphertext": ciphertext, "key_version": s.box.KeyVersion()})
	now := formatTime(s.now())
	if _, err := s.db.ExecContext(ctx, `
INSERT INTO settings (key, value_json, updated_at) VALUES (?, ?, ?)
ON CONFLICT(key) DO UPDATE SET value_json = excluded.value_json, updated_at = excluded.updated_at`,
		notificationsSettingKey, string(envelope), now); err != nil {
		return NotificationConfigView{}, internalError(err)
	}
	_ = s.recordAudit(ctx, actor, "notifications.update", "system", "notifications", "通知推送配置", "success",
		fmt.Sprintf("更新通知配置（启用=%v，事件=%d项）", next.Enabled, len(next.Events)))
	return maskNotificationConfig(next), nil
}

// TestNotification sends a synchronous test message to all configured channels.
func (s *Service) TestNotification(ctx context.Context, actor string) ([]notify.ChannelResult, error) {
	cfg, err := s.loadNotificationConfig(ctx)
	if err != nil {
		return nil, internalError(err)
	}
	if strings.TrimSpace(cfg.BarkURL) == "" && strings.TrimSpace(cfg.WebhookURL) == "" {
		return nil, badRequest("NO_NOTIFICATION_CHANNEL", "请先配置并保存 Bark 或 Webhook 推送地址")
	}
	msg := notify.Message{
		Event:     "test",
		Title:     "Modora 测试通知",
		Body:      "如果你看到这条消息，说明通知推送配置已正常工作。",
		Timestamp: s.now(),
	}
	results := s.notifier.Send(ctx, cfg, msg)
	okCount := 0
	for _, r := range results {
		if r.Success {
			okCount++
		}
	}
	outcome := "success"
	if okCount == 0 {
		outcome = "error"
	}
	_ = s.recordAudit(ctx, actor, "notifications.test", "system", "notifications", "通知推送配置", outcome,
		fmt.Sprintf("发送测试通知：%d/%d 渠道成功", okCount, len(results)))
	return results, nil
}

// WaitNotifications blocks until pending async notifications finish or timeout elapses.
func (s *Service) WaitNotifications(timeout time.Duration) {
	if s == nil {
		return
	}
	done := make(chan struct{})
	go func() {
		s.notifyWG.Wait()
		close(done)
	}()
	if timeout <= 0 {
		<-done
		return
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
	}
}

func (s *Service) dispatchNotification(event, title, body string) {
	if s.notifier == nil {
		return
	}
	cfg, err := s.loadNotificationConfig(context.Background())
	if err != nil || !notify.WantsEvent(cfg, event) {
		return
	}
	if strings.TrimSpace(cfg.BarkURL) == "" && strings.TrimSpace(cfg.WebhookURL) == "" {
		return
	}
	msg := notify.Message{
		Event:     event,
		Title:     title,
		Body:      body,
		Timestamp: s.now(),
	}
	s.notifyWG.Add(1)
	go func() {
		defer s.notifyWG.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		results := s.notifier.Send(ctx, cfg, msg)
		for _, r := range results {
			if !r.Success && r.Error != "" {
				_ = s.recordAudit(context.Background(), "system", "notifications.delivery_failed", "system", "notifications", r.Channel, "error", r.Channel+" 推送失败："+r.Error)
			}
		}
	}()
}
