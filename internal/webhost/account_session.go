package webhost

import "context"

// The wire token is useful to a browser across reloads. Only the verified
// account selects the slot on a shared host, even on a brand-new device.
func (r *sessionRunner) ownerKey(browserToken string) string {
	if r.login.User.ID != "" {
		return r.login.User.ID
	}
	return browserToken
}

// A start and a takeover both change who controls a slot. A takeover keeps
// its reservation until it has adopted the game the other page parked.
func (r *sessionRunner) reserveAccountSlot(id uint64) bool {
	s, key := r.server, r.login.User.ID
	s.parkedMu.Lock()
	if s.accountBusy[key] {
		s.parkedMu.Unlock()
		r.send(serverMessage{Kind: serverResumed, ID: id, Occupied: true})
		return false
	}
	if s.accountBusy == nil {
		s.accountBusy = make(map[string]bool)
	}
	s.accountBusy[key] = true
	s.parkedMu.Unlock()
	return true
}

func (s *Server) releaseAccountSlot(key string) {
	s.parkedMu.Lock()
	defer s.parkedMu.Unlock()
	delete(s.accountBusy, key)
}

// Reserve before inspecting or starting the archive. A confirmation stays
// with one socket and names one launch across a handoff or a later park.
func (r *sessionRunner) confirmAccountStart(message clientMessage) *serverMessage {
	s, key := r.server, r.login.User.ID
	s.parkedMu.Lock()
	defer s.parkedMu.Unlock()
	if s.sessionsClosed {
		return &serverMessage{Kind: serverError, ID: message.ID, Message: s.phrase("start.shutting-down")}
	}
	owner, parked := s.attached[key], s.parked[key]
	if owner != nil || parked != nil {
		var instance *gameInstance
		if owner != nil {
			instance = owner.instance
		} else if parked.closing == nil {
			instance = parked.instance
		}
		if instance == nil {
			return &serverMessage{Kind: serverResumed, ID: message.ID, Occupied: true}
		}
		approval := r.startApproval
		if approval == nil || approval.instance != instance || approval.path != message.Game ||
			approval.token != message.Token || approval.id != message.Confirmation {
			id, err := newResumeToken()
			if err != nil {
				return &serverMessage{Kind: serverError, ID: message.ID, Message: s.phrase("start.approval-failed")}
			}
			r.startApproval = &startApproval{id: id, path: message.Game, token: message.Token, instance: instance}
			return &serverMessage{Kind: serverResult, ID: message.ID, Confirmation: id, Message: s.phrase("start.replace-account", "game", instance.label)}
		}
	}
	r.startApproval = nil
	return nil
}

// The reservation excludes other starts while the archive, screen and slot are
// checked. By the time the approved game is asked to park it may have moved
// between controllers or ended, but no other launch can have taken its place.
func (r *sessionRunner) admitAccountStart(ctx context.Context, message clientMessage, directory, label string) (admitted bool) {
	s, key := r.server, r.login.User.ID
	claimed := false
	defer func() {
		if claimed && !admitted {
			s.releaseSaveDirectory(directory)
		}
	}()
	for ctx.Err() == nil {
		s.parkedMu.Lock()
		if s.sessionsClosed {
			s.parkedMu.Unlock()
			r.send(serverMessage{Kind: serverError, ID: message.ID, Message: s.phrase("start.shutting-down")})
			return false
		}
		owner, parked := s.attached[key], s.parked[key]
		if directory != "" && !claimed {
			held := s.claims[directory]
			switch {
			case held == nil:
				if err := s.takeSaveClaimLocked(directory, label); err != nil {
					s.parkedMu.Unlock()
					r.send(serverMessage{Kind: serverError, ID: message.ID, Message: s.saveClaimRefusal(err)})
					return false
				}
				claimed = true
			case parked != nil && parked.saveDirectory == directory:
				if parked.closing == nil {
					// Keep this lock through the old game's final writes and
					// transfer it to the replacement when Close returns.
					parked.saveDirectory = ""
					held.parked, held.label = false, label
					claimed = true
				}
			case owner != nil && owner.instance != nil && owner.instance.saveDirectory == directory:
				// The controller will park its claim along with the game.
			default:
				holder := held.label
				s.parkedMu.Unlock()
				r.send(serverMessage{Kind: serverError, ID: message.ID, Message: s.phrase("start.running-elsewhere", "holder", holder)})
				return false
			}
		}
		if owner == nil && parked == nil {
			if s.attached == nil {
				s.attached = make(map[string]*sessionRunner)
			}
			s.attached[key] = r
			r.admitted, r.admittedAs = true, label
			s.parkedMu.Unlock()
			return true
		}

		if parked != nil {
			done := s.closeParkedLocked(key, parked, "confirmed replacement")
			s.parkedMu.Unlock()
			// The reserved claim can only be released after Close finishes,
			// including when the requesting socket goes away in the meantime.
			<-done
			continue
		}
		instance := owner.instance
		s.parkedMu.Unlock()
		if owner == r {
			r.park()
		} else if err := owner.askHandoff(ctx, key, instance); err != nil {
			r.send(serverMessage{Kind: serverError, ID: message.ID, Message: err.Error()})
			return false
		}
		// The runner parked the approved instance or its game changed while
		// this request was in flight. Check the slot again before closing it.
	}
	return false
}
