package tray

// icon returns the tray image as a classic .ico: the Windows tray loads icon
// files, not PNGs.
func icon() []byte {
	ico, err := pngToICO(iconPNG)
	if err != nil {
		return nil
	}
	return ico
}
