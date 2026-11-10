package ui

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Pico's own tags, used for its help, command list, and errors. Colors come from the 256-color
// palette, which nearly every terminal supports.
var (
	accent = lipgloss.Color("141")
	teal   = lipgloss.Color("79")
	gray   = lipgloss.Color("245")
	red    = lipgloss.Color("203")
	amber  = lipgloss.Color("221")
	green  = lipgloss.Color("114")
)

func init() {
	styles["pico-title"] = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("231")).Background(lipgloss.Color("99"))
	styles["pico-heading"] = lipgloss.NewStyle().Bold(true).Foreground(accent)
	styles["pico-name"] = lipgloss.NewStyle().Foreground(teal)
	styles["pico-muted"] = lipgloss.NewStyle().Foreground(gray)
	styles["pico-accent"] = lipgloss.NewStyle().Foreground(accent)
	styles["pico-danger"] = lipgloss.NewStyle().Bold(true).Foreground(red)
	styles["pico-danger-border"] = lipgloss.NewStyle().Foreground(red)
	styles["pico-success"] = lipgloss.NewStyle().Bold(true).Foreground(green)
	styles["pico-warning"] = lipgloss.NewStyle().Bold(true).Foreground(amber)
}

// Box draws lines in a rounded frame with a title in its top border, at most width columns wide.
// Lines are plain text, printed as they are; long lines wrap inside the frame.
func Box(title string, lines []string, width int, ascii bool) string {
	corners := [4]string{"╭", "╮", "╰", "╯"}
	horizontal, vertical := "─", "│"
	if ascii {
		corners, horizontal, vertical = [4]string{"+", "+", "+", "+"}, "-", "|"
	}
	inner := 0
	var wrapped []string
	for _, line := range lines {
		for part := range strings.SplitSeq(ansi.Wrap(line, max(width-4, 10), ""), "\n") {
			wrapped = append(wrapped, part)
			inner = max(inner, ansi.StringWidth(part))
		}
	}
	inner = max(inner, ansi.StringWidth(title)+3)
	border := func(s string) string { return "<pico-danger-border>" + s + "</pico-danger-border>" }
	top := corners[0] + horizontal + " "
	topEnd := " " + strings.Repeat(horizontal, inner-ansi.StringWidth(title)-1) + corners[1]
	out := []string{border(top) + "<pico-danger>" + Escape(title) + "</pico-danger>" + border(topEnd)}
	for _, part := range wrapped {
		out = append(out, border(vertical)+" "+Escape(part)+strings.Repeat(" ", inner-ansi.StringWidth(part))+" "+border(vertical))
	}
	out = append(out, border(corners[2]+strings.Repeat(horizontal, inner+2)+corners[3]))
	return strings.Join(out, "\n")
}

// Panel frames already rendered lines in a rounded border with the title in its top edge.
// Every line is padded to the same width, so the panel is width columns wide.
func Panel(title string, lines []string, width int, ascii, decorated bool) string {
	corners := [4]string{"╭", "╮", "╰", "╯"}
	horizontal, vertical := "─", "│"
	if ascii {
		corners, horizontal, vertical = [4]string{"+", "+", "+", "+"}, "-", "|"
	}
	inner := max(width-4, ansi.StringWidth(title)+3)
	border := func(s string) string { return Format("<pico-accent>"+s+"</pico-accent>", decorated) }
	heading := Format("<pico-heading>"+Escape(title)+"</pico-heading>", decorated)
	out := []string{border(corners[0]+horizontal+" ") + heading + border(" "+strings.Repeat(horizontal, inner-ansi.StringWidth(title)-1)+corners[1])}
	for _, line := range lines {
		out = append(out, border(vertical)+" "+line+strings.Repeat(" ", max(inner-ansi.StringWidth(line), 0))+" "+border(vertical))
	}
	out = append(out, border(corners[2]+strings.Repeat(horizontal, inner+2)+corners[3]))
	return strings.Join(out, "\n")
}

// logo spells PICO in block letters, one string per row.
var logo = []string{
	"██████╗ ██╗ ██████╗  ██████╗ ",
	"██╔══██╗██║██╔════╝ ██╔═══██╗",
	"██████╔╝██║██║      ██║   ██║",
	"██╔═══╝ ██║██║      ██║   ██║",
	"██║     ██║╚██████╗ ╚██████╔╝",
	"╚═╝     ╚═╝ ╚═════╝  ╚═════╝ ",
}

// logoShades fade the logo from violet to pink, one 256-color shade per row.
var logoShades = []string{"99", "135", "141", "177", "213", "219"}

// Logo returns the PICO block letters, shaded when decorated.
func Logo(decorated bool) []string {
	lines := make([]string, len(logo))
	for i, line := range logo {
		lines[i] = line
		if decorated {
			lines[i] = lipgloss.NewStyle().Foreground(lipgloss.Color(logoShades[i])).Render(line)
		}
	}
	return lines
}

// LogoWidth is the printed width of the logo.
func LogoWidth() int {
	return ansi.StringWidth(logo[0])
}
