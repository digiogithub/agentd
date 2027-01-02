package app

// ApplyTopBar shows or removes the top bar as the settings say (UI thread).
// With the bar on, the questions orb is not shown: the bar replaces it.
func ApplyTopBar(a *Context) {
	h, ok := a.ShellHost().(TopBarHost)
	if !ok {
		return
	}
	if !a.Prefs.Get().TopBar {
		h.HideTopBar()
		return
	}
	if q, ok := a.ShellHost().(QuestionsHost); ok {
		q.HideOrb()
	}
	h.ShowTopBar()
}

// ResetTopBar puts the top bar back in the centre of the top edge.
func ResetTopBar(a *Context) {
	if err := a.Prefs.Update(func(s *Settings) { s.TopBarX = 0.5 }); err != nil {
		a.Toasts.Error("No se pudieron guardar los ajustes", err.Error())
	}
	if h, ok := a.ShellHost().(TopBarHost); ok {
		h.ResetTopBar()
	}
}
