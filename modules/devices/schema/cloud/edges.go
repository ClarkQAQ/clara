package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
)

func ExtendAccount() []ent.Edge {
	return []ent.Edge{
		edge.To("desktop_devices", DesktopDevice.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("devices", Device.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("ssh_keys", SSHKey.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func ExtendSession() []ent.Edge {
	return []ent.Edge{
		edge.To("desktop_login_codes", DesktopLoginCode.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("desktop_device_grants", DesktopDeviceGrant.Type).Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}
