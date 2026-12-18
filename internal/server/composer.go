package server

import (
	"clara/internal/composer"
	v1 "clara/internal/rpc/cloud/v1"
)

func composerContent(value *v1.ComposerContent) *composer.Content {
	if value == nil {
		return nil
	}
	content := &composer.Content{Parts: make([]composer.Part, 0, len(value.Parts))}
	for _, part := range value.Parts {
		var item composer.Part
		if skill := part.GetSkill(); skill != nil {
			item.Skill = &composer.Skill{Name: skill.Name, Path: skill.Path, EntryID: skill.EntryId, PackName: skill.PackName, Description: skill.Description}
		} else if wiki := part.GetWiki(); wiki != nil {
			item.Wiki = &composer.Wiki{SpaceID: wiki.SpaceId, PageID: wiki.PageId, Title: wiki.Title, Description: wiki.Description, SpaceName: wiki.SpaceName}
		} else if chat := part.GetChat(); chat != nil {
			item.Chat = &composer.Chat{ConversationID: chat.ConversationId, Title: chat.Title}
		} else if device := part.GetDevice(); device != nil {
			item.Device = &composer.Device{Kind: device.Kind, ID: device.Id, Name: device.Name}
		} else {
			item.Text = part.GetText()
		}
		content.Parts = append(content.Parts, item)
	}
	return content
}

func asComposerContent(content *composer.Content) *v1.ComposerContent {
	if content == nil {
		return nil
	}
	value := &v1.ComposerContent{Parts: make([]*v1.ComposerPart, 0, len(content.Parts))}
	for _, item := range content.Parts {
		part := &v1.ComposerPart{}
		if skill := item.Skill; skill != nil {
			part.Value = &v1.ComposerPart_Skill{Skill: &v1.Skill{Name: skill.Name, Path: skill.Path, EntryId: skill.EntryID, PackName: skill.PackName, Description: skill.Description}}
		} else if wiki := item.Wiki; wiki != nil {
			part.Value = &v1.ComposerPart_Wiki{Wiki: &v1.ComposerWiki{SpaceId: wiki.SpaceID, PageId: wiki.PageID, Title: wiki.Title, Description: wiki.Description, SpaceName: wiki.SpaceName}}
		} else if chat := item.Chat; chat != nil {
			part.Value = &v1.ComposerPart_Chat{Chat: &v1.ComposerChat{ConversationId: chat.ConversationID, Title: chat.Title}}
		} else if item.Device != nil {
			part.Value = &v1.ComposerPart_Device{Device: asComposerDevice(*item.Device)}
		} else {
			part.Value = &v1.ComposerPart_Text{Text: item.Text}
		}
		value.Parts = append(value.Parts, part)
	}
	return value
}

func asComposerDevice(device composer.Device) *v1.ComposerDevice {
	return &v1.ComposerDevice{Kind: device.Kind, Id: device.ID, Name: device.Name}
}
