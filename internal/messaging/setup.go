package messaging

import (
	"fmt"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/april/shorten-link/internal/service"
)

const (
	Exchange    = "shortlink"
	dlxName     = "shortlink.dlx"
	QueueClicks = "clicks"
	QueueDLQ    = "clicks.dlq"

	QueueNotifications    = "notifications"
	QueueNotificationsDLQ = "notifications.dlq"
)

func Setup(conn *amqp.Connection) error {
	ch, err := conn.Channel()
	if err != nil {
		return fmt.Errorf("messaging setup: open channel: %w", err)
	}
	defer ch.Close()

	if err := ch.ExchangeDeclare(Exchange, "topic", true, false, false, false, nil); err != nil {
		return fmt.Errorf("messaging setup: declare exchange: %w", err)
	}

	if err := ch.ExchangeDeclare(dlxName, "direct", true, false, false, false, nil); err != nil {
		return fmt.Errorf("messaging setup: declare dlx: %w", err)
	}

	if _, err := ch.QueueDeclare(QueueDLQ, true, false, false, false, nil); err != nil {
		return fmt.Errorf("messaging setup: declare dlq: %w", err)
	}
	if err := ch.QueueBind(QueueDLQ, "clicks.dead", dlxName, false, nil); err != nil {
		return fmt.Errorf("messaging setup: bind dlq: %w", err)
	}

	args := amqp.Table{
		"x-dead-letter-exchange":    dlxName,
		"x-dead-letter-routing-key": "clicks.dead",
	}
	if _, err := ch.QueueDeclare(QueueClicks, true, false, false, false, args); err != nil {
		return fmt.Errorf("messaging setup: declare clicks queue: %w", err)
	}
	if err := ch.QueueBind(QueueClicks, "link.clicked", Exchange, false, nil); err != nil {
		return fmt.Errorf("messaging setup: bind clicks queue: %w", err)
	}

	if _, err := ch.QueueDeclare(QueueNotificationsDLQ, true, false, false, false, nil); err != nil {
		return fmt.Errorf("messaging setup: declare notifications dlq: %w", err)
	}
	if err := ch.QueueBind(QueueNotificationsDLQ, "notifications.dead", dlxName, false, nil); err != nil {
		return fmt.Errorf("messaging setup: bind notifications dlq: %w", err)
	}

	nargs := amqp.Table{
		"x-dead-letter-exchange":    dlxName,
		"x-dead-letter-routing-key": "notifications.dead",
	}
	if _, err := ch.QueueDeclare(QueueNotifications, true, false, false, false, nargs); err != nil {
		return fmt.Errorf("messaging setup: declare notifications queue: %w", err)
	}
	for _, key := range []string{
		service.RouteLinkDisabled, service.RouteLinkEnabled,
		service.RouteLinkExpiring, service.RoutePasswordChanged,
	} {
		if err := ch.QueueBind(QueueNotifications, key, Exchange, false, nil); err != nil {
			return fmt.Errorf("messaging setup: bind notifications queue (%s): %w", key, err)
		}
	}

	return nil
}
