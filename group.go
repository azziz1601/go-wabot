package main

import (
	"context"
	"fmt"
	"strings"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

// groupJID memastikan JID grup (memperbaiki server ke @g.us).
func groupJID(jid types.JID) types.JID {
	if jid.Server != types.GroupServer {
		jid.Server = types.GroupServer
	}
	return jid
}

func parseUserJID(arg string) (types.JID, bool) {
	arg = strings.TrimPrefix(arg, "+")
	if arg == "" {
		return types.JID{}, false
	}
	return types.NewJID(arg, types.DefaultUserServer), true
}

// groupInfo menampilkan info dasar grup.
func groupInfo(ctx context.Context, c *whatsmeow.Client, jid types.JID) string {
	info, err := c.GetGroupInfo(ctx, groupJID(jid))
	if err != nil {
		return "gagal ambil info grup: " + err.Error()
	}
	return fmt.Sprintf("Nama: %s\nTopik: %s\nOwner: %s",
		info.Name, info.Topic, info.OwnerJID.User)
}

// groupInvite mengembalikan tautan undangan grup.
func groupInvite(ctx context.Context, c *whatsmeow.Client, jid types.JID) string {
	link, err := c.GetGroupInviteLink(ctx, groupJID(jid), false)
	if err != nil {
		return "gagal ambil link: " + err.Error()
	}
	return link
}

func groupAdd(ctx context.Context, c *whatsmeow.Client, jid types.JID, users []string) string {
	return updateParticipants(ctx, c, jid, users, whatsmeow.ParticipantChangeAdd, "tambah")
}

func groupRemove(ctx context.Context, c *whatsmeow.Client, jid types.JID, users []string) string {
	return updateParticipants(ctx, c, jid, users, whatsmeow.ParticipantChangeRemove, "hapus")
}

func groupPromote(ctx context.Context, c *whatsmeow.Client, jid types.JID, users []string) string {
	return updateParticipants(ctx, c, jid, users, whatsmeow.ParticipantChangePromote, "promosikan")
}

func groupDemote(ctx context.Context, c *whatsmeow.Client, jid types.JID, users []string) string {
	return updateParticipants(ctx, c, jid, users, whatsmeow.ParticipantChangeDemote, "turunkan")
}

func updateParticipants(ctx context.Context, c *whatsmeow.Client, jid types.JID, users []string, action whatsmeow.ParticipantChange, label string) string {
	jids := toJIDs(users)
	if len(jids) == 0 {
		return "tidak ada nomor valid"
	}
	if _, err := c.UpdateGroupParticipants(ctx, groupJID(jid), jids, action); err != nil {
		return "gagal " + label + ": " + err.Error()
	}
	return "berhasil " + label
}

func groupLeave(ctx context.Context, c *whatsmeow.Client, jid types.JID) string {
	if err := c.LeaveGroup(ctx, groupJID(jid)); err != nil {
		return "gagal keluar: " + err.Error()
	}
	return "bye"
}

func toJIDs(users []string) []types.JID {
	out := make([]types.JID, 0, len(users))
	for _, u := range users {
		if j, ok := parseUserJID(u); ok {
			out = append(out, j)
		}
	}
	return out
}
