// Package ent generates separate database clients for Clara Cloud and Clara Code.
package ent

//go:generate go tool ent generate --feature sql/lock,sql/modifier,sql/upsert ./cloud/schema
//go:generate go tool ent generate --feature sql/execquery ./code/schema
