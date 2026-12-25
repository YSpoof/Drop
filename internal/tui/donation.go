package tui

import (
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"drop/internal/config"
	"drop/internal/text"
)

// donationScreen is the donation reminder. The root shows it in the place of
// the menu while it is due.
type donationScreen struct {
	*services
	// closing is set when Close is marked, else Copy is.
	closing bool
	// copied is the result of the last copy, empty before one.
	copied copiedMsg
}

func newDonationScreen(s *services) *donationScreen { return &donationScreen{services: s} }

func (d *donationScreen) init() tea.Cmd { return nil }

func (d *donationScreen) update(msg tea.Msg) (transition, tea.Cmd) {
	switch msg := msg.(type) {
	case copiedMsg:
		d.copied = msg
	case tea.KeyPressMsg:
		switch msg.String() {
		case "left":
			d.closing = false
		case "right":
			d.closing = true
		case "enter":
			if !d.closing {
				return nil, d.copy(text.PixKey, text.PixKeyCopied, text.CopyPixFailed)
			}
			// A failed write leaves the reminder closed for this run, and
			// the settings screen says that nothing is saved.
			_ = d.config.Update(func(c *config.Config) { c.CLI.CloseReminder() })
			return toMenu, nil
		}
	}
	return nil, nil
}

func (d *donationScreen) view(width, height int) string {
	plain := lipgloss.NewStyle()
	copyKey, closeIt := choice(text.CopyPixKey, !d.closing), choice(text.Close, d.closing)
	actions := copyKey + " " + closeIt
	if lipgloss.Width(actions) > width {
		actions = copyKey + "\n" + closeIt
	}
	status := plain
	if d.copied.failed {
		status = errorStyle
	}
	return stackBlocks(width, height,
		wrapStyled(text.DonationTitle, width, titleStyle),
		wrapStyled(text.DonationBody, width, plain),
		wrapStyled(text.PixKeyLabel+"\n"+text.PixKey, width, plain),
		wrapStyled(actions, width, plain),
		// The detail of a failure comes from the clipboard tool.
		wrapStyled(text.Clean(d.copied.status), width, status),
		wrapKeys(text.DonationKeys, width),
	)
}
