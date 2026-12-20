package schema

import (
	"encoding/json"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
)

type RuntimeSetting struct {
	ent.Schema
}

func (RuntimeSetting) Annotations() []schema.Annotation {
	return []schema.Annotation{entsql.Table("runtime_settings"), entsql.Checks(map[string]string{"runtime_singleton": "singleton = 1"})}
}

func (RuntimeSetting) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("id").StorageKey("singleton"),
		field.Int64("revision").Default(0),
		field.Bool("registration"),
		field.Bool("ssh_enabled").Default(false),
		field.Int32("nostr_admission").Default(0),
		field.Int("max_concurrent_turns"),
		field.Int("quota_concurrent_turns"),
		field.Bool("tick_enabled").Default(true),
		field.Int64("tick_interval_ns").Default(0),
		field.Int64("max_file_bytes"),
		field.JSON("limit_overrides", json.RawMessage{}).Optional(),
		field.Int64("trash_retention_ns"),
		field.JSON("speech_voices", json.RawMessage{}),
		field.String("speech_default_voice"),
		field.Text("speech_instruction"),
		field.Float("speech_cfg_scale"),
		field.Int("speech_seed"),
		field.Int64("speech_request_timeout_ns"),
		field.Int64("speech_max_audio_bytes"),
	}
}
