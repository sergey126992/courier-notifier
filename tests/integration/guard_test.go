package integration_test

import (
	"strings"
	"testing"
)

func TestSchemaGuardIndexes(t *testing.T) {
	requirePool(t)

	indexes := []struct {
		name    string
		unique  bool
		partial bool
	}{
		{"notifications_event_recipient_channel_unique", true, false},
		{"notification_attempts_notification_attempt_unique", true, false},
		{"notification_dedup_event_recipient_channel_unique", true, false},
		{"inbox_messages_message_consumer_unique", true, false},
		{"outbox_messages_message_id_unique", true, false},
		{"channel_bindings_active_unique", true, true},
		{"dlq_entries_notification_channel_unique", true, false},
		{"notification_preferences_user_event_unique", true, false},
		{"device_tokens_token_unique", true, false},
		{"telegram_link_tokens_token_hash_unique", true, false},

		{"notifications_status_created_at_index", false, false},
		{"notifications_order_id_index", false, false},
		{"notifications_deferred_until_index", false, true},
		{"notifications_next_attempt_at_index", false, true},
		{"notification_attempts_created_at_index", false, false},
		{"notification_dedup_created_at_index", false, false},
		{"inbox_messages_created_at_index", false, false},
		{"outbox_messages_pending_index", false, true},
		{"recipient_contacts_updated_at_index", false, false},
		{"channel_bindings_user_id_index", false, false},
		{"push_messages_recipient_created_index", false, false},
		{"dlq_entries_state_failed_at_index", false, false},
		{"dlq_entries_resolved_at_index", false, false},
		{"dlq_entries_channel_failed_at_index", false, false},
		{"notification_preferences_user_id_index", false, false},
		{"device_tokens_user_id_active_index", false, true},
		{"device_tokens_platform_index", false, false},
		{"telegram_link_tokens_user_created_index", false, false},
		{"telegram_link_tokens_expires_at_index", false, false},
	}

	for _, index := range indexes {
		definition, ok := indexDefinition(t, index.name)
		if !ok {
			t.Errorf("нет индекса %s", index.name)
			continue
		}
		if index.unique && !strings.Contains(definition, "UNIQUE") {
			t.Errorf("индекс %s должен быть уникальным: %s", index.name, definition)
		}
		if index.partial != strings.Contains(definition, "WHERE") {
			t.Errorf("частичность индекса %s не совпадает: %s", index.name, definition)
		}
	}
}

func TestSchemaGuardConstraints(t *testing.T) {
	pool := requirePool(t)

	constraints := []struct {
		name      string
		constType string
	}{
		{"notifications_status_check", "c"},
		{"notifications_channel_check", "c"},
		{"notifications_recipient_role_check", "c"},
		{"notifications_attempts_check", "c"},
		{"notifications_event_recipient_channel_unique", "u"},
		{"notification_attempts_attempt_check", "c"},
		{"notification_attempts_status_check", "c"},
		{"notification_attempts_notification_attempt_unique", "u"},
		{"notification_dedup_channel_check", "c"},
		{"notification_dedup_event_recipient_channel_unique", "u"},
		{"inbox_messages_status_check", "c"},
		{"inbox_messages_message_consumer_unique", "u"},
		{"outbox_messages_message_id_unique", "u"},
		{"outbox_messages_attempts_check", "c"},
		{"channel_bindings_channel_check", "c"},
		{"channel_bindings_address_check", "c"},
		{"dlq_entries_state_check", "c"},
		{"dlq_entries_channel_check", "c"},
		{"dlq_entries_attempts_check", "c"},
		{"dlq_entries_replay_count_check", "c"},
		{"dlq_entries_notification_channel_unique", "u"},
		{"notification_preferences_user_event_unique", "u"},
		{"notification_preferences_channels_array_check", "c"},
		{"notification_preferences_quiet_hours_object_check", "c"},
		{"device_tokens_token_unique", "u"},
		{"device_tokens_token_check", "c"},
		{"telegram_link_tokens_token_hash_unique", "u"},
		{"telegram_link_tokens_token_hash_check", "c"},
	}

	for _, constraint := range constraints {
		var count int
		if err := pool.QueryRow(testContext(t), `SELECT count(*) FROM pg_constraint WHERE conname = $1 AND contype = $2`, constraint.name, constraint.constType).Scan(&count); err != nil {
			t.Fatalf("проверка ограничения %s: %v", constraint.name, err)
		}
		if count == 0 {
			t.Errorf("нет ограничения %s типа %s", constraint.name, constraint.constType)
		}
	}
}

func TestSchemaGuardForeignKeys(t *testing.T) {
	pool := requirePool(t)

	rows, err := pool.Query(testContext(t), `SELECT conrelid::regclass::text, confrelid::regclass::text, confdeltype
		FROM pg_constraint WHERE contype = 'f' ORDER BY conrelid::regclass::text`)
	if err != nil {
		t.Fatalf("чтение внешних ключей: %v", err)
	}
	defer rows.Close()

	type foreignKey struct {
		table    string
		refTable string
		action   string
	}
	found := make([]foreignKey, 0)
	for rows.Next() {
		var item foreignKey
		if err := rows.Scan(&item.table, &item.refTable, &item.action); err != nil {
			t.Fatalf("чтение внешнего ключа: %v", err)
		}
		found = append(found, item)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("чтение внешних ключей: %v", err)
	}

	expected := map[string]foreignKey{
		"notification_attempts": {table: "notification_attempts", refTable: "notifications", action: "c"},
		"push_messages":         {table: "push_messages", refTable: "notifications", action: "n"},
	}
	if len(found) != len(expected) {
		t.Fatalf("внешних ключей = %d, ожидалось %d: %+v", len(found), len(expected), found)
	}
	for _, item := range found {
		want, ok := expected[item.table]
		if !ok {
			t.Errorf("неожиданный внешний ключ %s -> %s", item.table, item.refTable)
			continue
		}
		if item.refTable != want.refTable || item.action != want.action {
			t.Errorf("внешний ключ %s: %s/%s, ожидалось %s/%s", item.table, item.refTable, item.action, want.refTable, want.action)
		}
	}

	var dlqForeignKeys int
	if err := pool.QueryRow(testContext(t), `SELECT count(*) FROM pg_constraint WHERE conrelid = 'dlq_entries'::regclass AND contype = 'f'`).Scan(&dlqForeignKeys); err != nil {
		t.Fatalf("проверка внешних ключей DLQ: %v", err)
	}
	if dlqForeignKeys != 0 {
		t.Errorf("у dlq_entries не должно быть внешних ключей, найдено %d", dlqForeignKeys)
	}
}

func indexDefinition(t *testing.T, name string) (string, bool) {
	t.Helper()

	var definition string
	err := testPool.QueryRow(testContext(t), `SELECT indexdef FROM pg_indexes WHERE schemaname = 'public' AND indexname = $1`, name).Scan(&definition)
	if err != nil {
		return "", false
	}
	return definition, true
}
