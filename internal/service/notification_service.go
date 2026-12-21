package service

import "context"

type NotificationService struct {
	repo NotificationRepository
}

func NewNotificationService(repo NotificationRepository) *NotificationService {
	return &NotificationService{repo: repo}
}

type NotificationPage struct {
	Items   []*Notification
	HasMore bool
	Unread  int64
}

func (s *NotificationService) List(ctx context.Context, userID, beforeID int64) (*NotificationPage, error) {
	items, err := s.repo.ListByUser(ctx, userID, beforeID, NotificationPageSize+1)
	if err != nil {
		return nil, err
	}
	more := len(items) > NotificationPageSize
	if more {
		items = items[:NotificationPageSize]
	}
	unread, err := s.repo.CountUnread(ctx, userID)
	if err != nil {
		return nil, err
	}
	return &NotificationPage{Items: items, HasMore: more, Unread: unread}, nil
}

func (s *NotificationService) MarkRead(ctx context.Context, userID, id int64) error {
	return s.repo.MarkRead(ctx, userID, id)
}

func (s *NotificationService) MarkAllRead(ctx context.Context, userID int64) error {
	return s.repo.MarkAllRead(ctx, userID)
}
