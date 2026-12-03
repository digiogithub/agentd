package team

// Channel access rules (design §6, §11, §14), pinned by implementation:
//
//   - members: "*" or user names; an empty list means every roster member.
//   - observers: users who may read the channel but never post.
//   - post: "*" or user names allowed to post; an empty list means every
//     channel member (observers excluded).
//   - a member whose role cannot act (observer) never posts.
//   - a frozen channel refuses every post.

func listHas(list []string, user string) bool {
	for _, u := range list {
		if u == "*" || u == user {
			return true
		}
	}
	return false
}

// ChannelByName returns the channel with that name.
func (b *RosterBody) ChannelByName(name string) (*Channel, bool) {
	for i := range b.Channels {
		if b.Channels[i].Name == name {
			return &b.Channels[i], true
		}
	}
	return nil, false
}

// IsMember reports whether user is a (posting-capable) member of the channel.
func (c *Channel) IsMember(user string) bool {
	return len(c.Members) == 0 || listHas(c.Members, user)
}

// CanRead reports whether user may join the channel (member or observer).
func (c *Channel) CanRead(user string) bool {
	return c.IsMember(user) || listHas(c.Observers, user)
}

// CanPost reports whether user may post to the channel (ignoring the role and
// the frozen flag: see RosterBody.CanPost).
func (c *Channel) CanPost(user string) bool {
	if !c.IsMember(user) {
		return false
	}
	if len(c.Post) == 0 {
		return true
	}
	return listHas(c.Post, user)
}

// CanPost reports whether user may post to channel name now: the channel
// exists and is not frozen, the member exists, has not expired and may act,
// and the channel's lists allow it.
func (b *RosterBody) CanPost(user, channel string) bool {
	m, ok := b.MemberByUser(user)
	if !ok || !m.CanAct() {
		return false
	}
	c, ok := b.ChannelByName(channel)
	return ok && !c.Frozen && c.CanPost(user)
}

// SharedChannel reports whether two users both may read at least one of the
// channels in a and b (channel names each user joined).
func SharedChannel(a, b []string) bool {
	for _, x := range a {
		for _, y := range b {
			if x == y {
				return true
			}
		}
	}
	return false
}
