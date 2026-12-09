package moderators

import "auc/backend/internal/httpapi/dto"

func toModerator(m Moderator) dto.Moderator {
	return dto.Moderator{
		ID: m.ID, UserID: m.UserID, Name: m.Name, Status: string(m.Status), Source: string(m.Source),
		Preset: string(m.Preset), Permissions: m.Permissions.Names(), Version: m.Version,
		ExpiresAt: m.ExpiresAt, Blocked: m.Blocked,
	}
}

func toInvite(i Invite) dto.Invite {
	return dto.Invite{
		ID: i.ID, Preset: string(i.Preset), Permissions: i.Permissions.Names(),
		CreatedAt: i.CreatedAt, ExpiresAt: i.ExpiresAt, State: string(i.State), UsedBy: i.UsedBy,
	}
}

// toModerating converts a grant to the moderator's view of it; the live auction and display
// settings are filled in by the caller.
func toModerating(m Moderating) dto.Moderating {
	return dto.Moderating{
		StreamerID: m.StreamerID, StreamerHandle: m.StreamerHandle, StreamerName: m.StreamerName,
		Preset: string(m.Preset), Permissions: m.Permissions.Names(),
	}
}

func toPreview(p InvitePreview) dto.InvitePreview {
	return dto.InvitePreview{
		StreamerHandle: p.StreamerHandle, StreamerName: p.StreamerName, Preset: string(p.Preset),
		Permissions: p.Permissions.Names(), ExpiresAt: p.ExpiresAt,
	}
}
