package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"
)

// Data structures mapping to the worldcup2026 JSON files
type Team struct {
	ID       string `json:"id"`
	NameEn   string `json:"name_en"`
	NameFa   string `json:"name_fa"`
	Flag     string `json:"flag"`
	FifaCode string `json:"fifa_code"`
	Iso2     string `json:"iso2"`
	Groups   string `json:"groups"`
}

type Match struct {
	ID          string `json:"id"`
	HomeTeamID  string `json:"home_team_id"`
	AwayTeamID  string `json:"away_team_id"`
	HomeScore   string `json:"home_score"`
	AwayScore   string `json:"away_score"`
	HomeScorers string `json:"home_scorers"`
	AwayScorers string `json:"away_scorers"`
	Group       string `json:"group"`
	Matchday    string `json:"matchday"`
	LocalDate   string `json:"local_date"`
	StadiumID   string `json:"stadium_id"`
	Finished    string `json:"finished"`
	TimeElapsed string `json:"time_elapsed"`
	Type        string `json:"type"`

	// Populated fields
	HomeTeamName string
	AwayTeamName string
	HomeTeamISO  string
	AwayTeamISO  string
}

type Stadium struct {
	ID        string `json:"id"`
	NameEn    string `json:"name_en"`
	CityEn    string `json:"city_en"`
	CountryEn string `json:"country_en"`
}

// Global state variables
var (
	allMatches      []Match
	filteredMatches []Match
	teamMap         map[string]Team
	stadiumMap      map[string]Stadium

	selectedIdx   = 0
	viewportStart = 0
	mode          = "menu" // "menu" or "match"

	searchActive = false
	searchQuery  = ""

	// Real-time Simulation State for the selected match
	currentMatch Match
	simClock     = 0
	simHomeScore = 0
	simAwayScore = 0
	simHomeList  []string
	simAwayList  []string
	simActive    = false

	// Remote updates control
	lastPollTime time.Time
)

func main() {
	rand.Seed(time.Now().UnixNano())

	// Initialize terminal cleanup on exit
	cleanupChan := make(chan os.Signal, 1)
	signal.Notify(cleanupChan, os.Interrupt, syscall.SIGTERM)

	// Put terminal in raw mode
	oldState, err := term.MakeRaw(int(os.Stdin.Fd()))
	if err != nil {
		fmt.Printf("Error entering raw terminal mode: %v\n", err)
		return
	}
	// Restore terminal state on exit
	restoreTerminal := func() {
		term.Restore(int(os.Stdin.Fd()), oldState)
		fmt.Print("\033[?25h") // Show cursor
		fmt.Print("\033[H\033[2J") // Clear screen on exit
	}
	defer restoreTerminal()

	// Hide cursor
	fmt.Print("\033[?25l")

	// Goroutine to handle interrupt signals
	go func() {
		<-cleanupChan
		restoreTerminal()
		os.Exit(0)
	}()

	// Show initial loading screen
	drawLoading()

	// Load all datasets
	var loadErr error
	allMatches, teamMap, stadiumMap, loadErr = loadData()
	if loadErr != nil {
		restoreTerminal()
		fmt.Printf("Error loading data: %v\n", loadErr)
		return
	}
	filteredMatches = allMatches

	// Setup non-blocking input channel
	keysChan := make(chan KeyEvent)
	go inputLoop(keysChan)

	// Ticker for real-time simulation updates and network polling
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	// Initial render
	redraw()

	pollInterval := 10 * time.Second
	lastPollTime = time.Now()

	for {
		select {
		case ev := <-keysChan:
			if ev.Err != nil {
				return
			}
			processKey(ev.Key)
			redraw()

		case <-ticker.C:
			// In match mode, check if we need to update simulation or poll remote values
			if mode == "match" {
				if simActive {
					// Tick simulation: every 3 ticks (1.5 seconds) = 1 minute of match time
					tickCounter++
					if tickCounter >= 3 {
						tickCounter = 0
						updateSimulation()
						redraw()
					}
				} else {
					// Poll for remote updates if we are not simulating and poll interval passed
					if time.Since(lastPollTime) >= pollInterval {
						pollRemoteUpdates()
						redraw()
					}
				}
			}
		}
	}
}

var tickCounter = 0

type KeyEvent struct {
	Key string
	Err error
}

func inputLoop(keysChan chan KeyEvent) {
	reader := bufio.NewReader(os.Stdin)
	for {
		key, err := readKey(reader)
		keysChan <- KeyEvent{Key: key, Err: err}
		if err != nil {
			return
		}
	}
}

// readKey parses keyboard input and handles escape sequences (arrow keys, ESC)
func readKey(reader *bufio.Reader) (string, error) {
	char, err := reader.ReadByte()
	if err != nil {
		return "", err
	}
	if char == 27 { // Escape character
		// Look ahead to see if it's an arrow key escape sequence
		if reader.Buffered() >= 2 {
			b1, _ := reader.ReadByte()
			b2, _ := reader.ReadByte()
			if b1 == 91 {
				switch b2 {
				case 65:
					return "up", nil
				case 66:
					return "down", nil
				case 67:
					return "right", nil
				case 68:
					return "left", nil
				}
			}
		}
		return "esc", nil
	}
	if char == 13 || char == 10 {
		return "enter", nil
	}
	if char == 127 || char == 8 {
		return "backspace", nil
	}
	return string(char), nil
}

// processKey manages state updates based on the user's keystrokes
func processKey(key string) {
	if mode == "menu" {
		if searchActive {
			switch key {
			case "esc":
				searchActive = false
				searchQuery = ""
				filterMatches()
			case "enter":
				searchActive = false
			case "backspace":
				if len(searchQuery) > 0 {
					searchQuery = searchQuery[:len(searchQuery)-1]
					filterMatches()
				}
			default:
				// Only append printable ASCII chars
				if len(key) == 1 && key[0] >= 32 && key[0] <= 126 {
					searchQuery += key
					filterMatches()
				}
			}
		} else {
			switch key {
			case "up":
				if selectedIdx > 0 {
					selectedIdx--
				}
			case "down":
				if selectedIdx < len(filteredMatches)-1 {
					selectedIdx++
				}
			case "/":
				searchActive = true
				searchQuery = ""
				selectedIdx = 0
			case "enter":
				if len(filteredMatches) > 0 {
					// Select match and open match view
					currentMatch = filteredMatches[selectedIdx]
					mode = "match"
					// Set initial simulation values
					simClock = 0
					simHomeScore = 0
					simAwayScore = 0
					simHomeList = parseScorers(currentMatch.HomeScorers)
					simAwayList = parseScorers(currentMatch.AwayScorers)
					// Parse scores if already started
					if currentMatch.Finished == "TRUE" || currentMatch.HomeScore != "0" || currentMatch.AwayScore != "0" {
						hVal := 0
						fmt.Sscanf(currentMatch.HomeScore, "%d", &hVal)
						aVal := 0
						fmt.Sscanf(currentMatch.AwayScore, "%d", &aVal)
						simHomeScore = hVal
						simAwayScore = aVal
					}
					simActive = false
				}
			case "esc", "q", "Q":
				os.Exit(0)
			}
		}
	} else if mode == "match" {
		switch key {
		case "esc", "q", "Q":
			mode = "menu"
			simActive = false
		case "r", "R", " ":
			simActive = !simActive
			if simActive && simClock >= 90 {
				// Reset simulation if it reached the end
				simClock = 0
				simHomeScore = 0
				simAwayScore = 0
				simHomeList = nil
				simAwayList = nil
			}
		case "g", "G":
			// Manually add home goal
			simHomeScore++
			simHomeList = append(simHomeList, fmt.Sprintf("%s (%d')", randomScorer(currentMatch.HomeTeamISO), simClock))
		case "h", "H":
			// Manually add away goal
			simAwayScore++
			simAwayList = append(simAwayList, fmt.Sprintf("%s (%d')", randomScorer(currentMatch.AwayTeamISO), simClock))
		}
	}
}

// filterMatches filters the matches list in real-time
func filterMatches() {
	var filtered []Match
	q := strings.ToLower(searchQuery)
	for _, m := range allMatches {
		if q == "" ||
			strings.Contains(strings.ToLower(m.HomeTeamName), q) ||
			strings.Contains(strings.ToLower(m.AwayTeamName), q) ||
			strings.Contains(strings.ToLower(m.Group), q) ||
			strings.Contains(strings.ToLower(m.Type), q) {
			filtered = append(filtered, m)
		}
	}
	filteredMatches = filtered
	if selectedIdx >= len(filteredMatches) {
		selectedIdx = 0
	}
}

// updateSimulation advances the simulation clock and rolls for random goals
func updateSimulation() {
	if simClock < 90 {
		simClock++

		// 2.5% chance for a goal on each minute
		if rand.Float64() < 0.025 {
			// Determine which team scores
			if rand.Float64() < 0.5 {
				simHomeScore++
				simHomeList = append(simHomeList, fmt.Sprintf("%s (%d')", randomScorer(currentMatch.HomeTeamISO), simClock))
			} else {
				simAwayScore++
				simAwayList = append(simAwayList, fmt.Sprintf("%s (%d')", randomScorer(currentMatch.AwayTeamISO), simClock))
			}
		}
	} else {
		simActive = false
	}
}

// pollRemoteUpdates checks for remote API updates in the background
func pollRemoteUpdates() {
	lastPollTime = time.Now()
	refreshed, err := fetchMatches()
	if err != nil {
		return // Ignore silent failures
	}

	// Update local memory representations
	allMatches = refreshed
	for i := range allMatches {
		hTeam, hExists := teamMap[allMatches[i].HomeTeamID]
		if hExists {
			allMatches[i].HomeTeamName = hTeam.NameEn
			allMatches[i].HomeTeamISO = hTeam.Iso2
		}
		aTeam, aExists := teamMap[allMatches[i].AwayTeamID]
		if aExists {
			allMatches[i].AwayTeamName = aTeam.NameEn
			allMatches[i].AwayTeamISO = aTeam.Iso2
		}
	}

	// Sync current match details
	for _, m := range allMatches {
		if m.ID == currentMatch.ID {
			currentMatch = m
			if !simActive {
				hVal, aVal := 0, 0
				fmt.Sscanf(m.HomeScore, "%d", &hVal)
				fmt.Sscanf(m.AwayScore, "%d", &aVal)
				simHomeScore = hVal
				simAwayScore = aVal
				simHomeList = parseScorers(m.HomeScorers)
				simAwayList = parseScorers(m.AwayScorers)
			}
			break
		}
	}
	filterMatches()
}

// redraw handles terminal redrawing with cursor positioning
func redraw() {
	// Print escape code to move cursor to home position (0,0)
	fmt.Print("\033[H")

	if mode == "menu" {
		renderMenu()
	} else if mode == "match" {
		renderMatch()
	}
}

func drawLoading() {
	fmt.Print("\033[H\033[2J") // Clear screen
	fmt.Print("\r\n\r\n")
	fmt.Print("   \033[1;36mFIFA WORLD CUP 2026 MATCH CENTER\033[0m\r\n")
	fmt.Print("   --------------------------------\r\n")
	fmt.Print("   Fetching latest matches & team schedules...\r\n")
	fmt.Print("   Please wait...\r\n")
}

func renderMenu() {
	// Header
	fmt.Print("\033[1;37m======================================================================\r\n")
	fmt.Print("               FIFA WORLD CUP 2026 - TERMINAL HUB                     \r\n")
	fmt.Print("======================================================================\033[0m\r\n")
	fmt.Print("  Controls: [Up/Down] Navigate | [Enter] Match Center | [/] Search | [Q] Quit\r\n")
	fmt.Print("----------------------------------------------------------------------\r\n")

	// Search bar representation
	if searchActive {
		fmt.Printf("  \033[1;33mSearch Team/Group:\033[0m %s█                                  \r\n", searchQuery)
	} else if searchQuery != "" {
		fmt.Printf("  \033[1;32mActive Filter:\033[0m %s (Press '/' to change, ESC to clear)   \r\n", searchQuery)
	} else {
		fmt.Print("  \033[1;30mType '/' to search for countries or groups...                       \033[0m\r\n")
	}
	fmt.Print("----------------------------------------------------------------------\r\n")

	// Adjust viewport
	viewportHeight := 14
	if len(filteredMatches) == 0 {
		fmt.Print("\r\n")
		fmt.Print("   No matching games found. Press ESC to clear search.\r\n")
		for i := 0; i < viewportHeight-2; i++ {
			fmt.Print("\r\n")
		}
		fmt.Print("----------------------------------------------------------------------\r\n")
		return
	}

	if selectedIdx < viewportStart {
		viewportStart = selectedIdx
	} else if selectedIdx >= viewportStart+viewportHeight {
		viewportStart = selectedIdx - viewportHeight + 1
	}

	// Render scrollable viewport
	for i := 0; i < viewportHeight; i++ {
		idx := viewportStart + i
		if idx >= len(filteredMatches) {
			// Clear rest of viewport lines
			fmt.Print("                                                                      \r\n")
			continue
		}

		m := filteredMatches[idx]
		scoreStr := "vs"
		if m.Finished == "TRUE" || m.HomeScore != "0" || m.AwayScore != "0" {
			scoreStr = fmt.Sprintf("%s - %s", m.HomeScore, m.AwayScore)
		}

		// Stage label
		stage := "Group " + m.Group
		if m.Type != "group" {
			stage = strings.Title(m.Type)
		}

		matchLine := fmt.Sprintf("[%s] %-10s %-20s %-7s %-20s (%s)", m.ID, stage, m.HomeTeamName, scoreStr, m.AwayTeamName, m.LocalDate)

		// Trim line to terminal boundary
		if len(matchLine) > 68 {
			matchLine = matchLine[:68]
		}

		if idx == selectedIdx {
			fmt.Printf("\033[1;36m▶ %-68s\033[0m\r\n", matchLine)
		} else {
			fmt.Printf("  %-68s\r\n", matchLine)
		}
	}

	fmt.Print("----------------------------------------------------------------------\r\n")
	fmt.Printf("  Showing match %d-%d of %d matches                                   \r\n",
		viewportStart+1, min(viewportStart+viewportHeight, len(filteredMatches)), len(filteredMatches))
	fmt.Print("======================================================================\r\n")
}

func renderMatch() {
	// Gather stadium details
	stadiumName := "Unknown Stadium"
	stadiumCity := "Unknown City"
	stadiumCountry := ""
	if stad, ok := stadiumMap[currentMatch.StadiumID]; ok {
		stadiumName = stad.NameEn
		stadiumCity = stad.CityEn
		stadiumCountry = stad.CountryEn
	}

	// Header info
	stage := "Group " + currentMatch.Group
	if currentMatch.Type != "group" {
		stage = strings.Title(currentMatch.Type)
	}

	fmt.Print("\033[1;37m======================================================================\r\n")
	fmt.Printf("               FIFA WORLD CUP 2026 - MATCH CENTER (ID: %s)           \r\n", currentMatch.ID)
	fmt.Print("======================================================================\033[0m\r\n")

	// Time elapsed and status banner
	var statusBanner string
	if simActive {
		statusBanner = fmt.Sprintf("\033[1;31m● LIVE SIMULATION (%d')\033[0m", simClock)
	} else if currentMatch.Finished == "TRUE" {
		statusBanner = "\033[1;32m● FINISHED\033[0m"
	} else if simClock > 0 {
		statusBanner = fmt.Sprintf("\033[1;33m● PAUSED (%d')\033[0m", simClock)
	} else {
		statusBanner = fmt.Sprintf("\033[1;34m● SCHEDULED (%s)\033[0m", currentMatch.LocalDate)
	}

	fmt.Printf("  Stage: %-12s | Venue: %s (%s, %s)\r\n", stage, stadiumName, stadiumCity, stadiumCountry)
	fmt.Printf("  Status: %-35s | Local Date: %s\r\n", statusBanner, currentMatch.LocalDate)
	fmt.Print("----------------------------------------------------------------------\r\n")
	fmt.Print("\r\n")

	// Print Team Names Headers centered
	homeHeader := centerString(currentMatch.HomeTeamName, 12)
	awayHeader := centerString(currentMatch.AwayTeamName, 12)
	fmt.Printf("    %s               %s\r\n", homeHeader, awayHeader)
	fmt.Print("\r\n")

	// Fetch Flags ASCII Art
	homeFlag := generateFlag(currentMatch.HomeTeamISO)
	awayFlag := generateFlag(currentMatch.AwayTeamISO)

	// "X" separator ASCII art
	var xArt = []string{
		" \\   / ",
		"  \\ /  ",
		"   X   ",
		"  / \\  ",
		" /   \\ ",
	}

	// Print Flags and X side-by-side
	for i := 0; i < 5; i++ {
		fmt.Printf("    %s    \033[1;35m%s\033[0m    %s\r\n", homeFlag[i], xArt[i], awayFlag[i])
	}

	// Score boxes
	homeBox := drawGoalsBox(simHomeScore)
	awayBox := drawGoalsBox(simAwayScore)

	// Print Score boxes centered
	for i := 0; i < 3; i++ {
		fmt.Printf("      %s                  %s\r\n", homeBox[i], awayBox[i])
	}

	// Scorer details
	drawScorers(simHomeList, simAwayList)

	fmt.Print("\r\n")
	fmt.Print("----------------------------------------------------------------------\r\n")
	fmt.Print("  Controls: [ESC/Q] Back | [Space/R] Toggle Sim | [G] Add Home Goal | [H] Add Away Goal\r\n")
	fmt.Print("======================================================================\r\n")
}

// generateFlag draws a colorful representation of the flag using ANSI block characters
func generateFlag(isoCode string) []string {
	isoCode = strings.ToUpper(isoCode)
	lines := make([]string, 5)

	reset := "\033[0m"
	black := "\033[48;5;16m"
	red := "\033[48;5;196m"
	green := "\033[48;5;34m"
	yellow := "\033[48;5;226m"
	blue := "\033[48;5;21m"
	white := "\033[48;5;231m"
	lightBlue := "\033[48;5;75m"
	maroon := "\033[48;5;88m"
	gold := "\033[48;5;214m"

	switch isoCode {
	case "FR", "FRA":
		for i := 0; i < 5; i++ {
			lines[i] = blue + "    " + white + "    " + red + "    " + reset
		}
	case "IT", "ITA":
		for i := 0; i < 5; i++ {
			lines[i] = green + "    " + white + "    " + red + "    " + reset
		}
	case "BE", "BEL":
		for i := 0; i < 5; i++ {
			lines[i] = black + "    " + yellow + "    " + red + "    " + reset
		}
	case "DE", "GER":
		lines[0] = black + "            " + reset
		lines[1] = black + "            " + reset
		lines[2] = red + "            " + reset
		lines[3] = yellow + "            " + reset
		lines[4] = yellow + "            " + reset
	case "NL", "NED":
		lines[0] = red + "            " + reset
		lines[1] = red + "            " + reset
		lines[2] = white + "            " + reset
		lines[3] = blue + "            " + reset
		lines[4] = blue + "            " + reset
	case "AR", "ARG":
		lines[0] = lightBlue + "            " + reset
		lines[1] = lightBlue + "            " + reset
		lines[2] = white + "    " + yellow + "  " + white + "      " + reset
		lines[3] = lightBlue + "            " + reset
		lines[4] = lightBlue + "            " + reset
	case "BR", "BRA":
		lines[0] = green + "            " + reset
		lines[1] = green + "    " + yellow + "    " + green + "    " + reset
		lines[2] = green + "  " + yellow + "  " + blue + "  " + yellow + "  " + green + "  " + reset
		lines[3] = green + "    " + yellow + "    " + green + "    " + reset
		lines[4] = green + "            " + reset
	case "CA", "CAN":
		for i := 0; i < 5; i++ {
			if i == 2 {
				lines[i] = red + "   " + white + "   " + red + " " + white + "   " + red + "   " + reset
			} else if i == 1 || i == 3 {
				lines[i] = red + "   " + white + "  " + red + "   " + white + "  " + red + "   " + reset
			} else {
				lines[i] = red + "   " + white + "      " + red + "   " + reset
			}
		}
	case "MX", "MEX":
		for i := 0; i < 5; i++ {
			if i == 2 {
				lines[i] = green + "    " + white + " " + gold + "  " + white + " " + red + "    " + reset
			} else {
				lines[i] = green + "    " + white + "    " + red + "    " + reset
			}
		}
	case "ES", "ESP":
		lines[0] = red + "            " + reset
		lines[1] = yellow + "            " + reset
		lines[2] = yellow + "  " + red + " " + yellow + "         " + reset
		lines[3] = yellow + "            " + reset
		lines[4] = red + "            " + reset
	case "US", "USA":
		lines[0] = blue + "     " + red + "       " + reset
		lines[1] = blue + "  " + white + "  " + blue + " " + white + "       " + reset
		lines[2] = blue + "     " + red + "       " + reset
		lines[3] = white + "            " + reset
		lines[4] = red + "            " + reset
	case "EN", "ENG", "GB-ENG":
		for i := 0; i < 5; i++ {
			if i == 2 {
				lines[i] = red + "            " + reset
			} else {
				lines[i] = white + "     " + red + "  " + white + "     " + reset
			}
		}
	case "PT", "POR":
		for i := 0; i < 5; i++ {
			if i == 2 {
				lines[i] = green + "    " + gold + "  " + red + "      " + reset
			} else {
				lines[i] = green + "    " + red + "        " + reset
			}
		}
	case "ZA", "RSA":
		lines[0] = red + "     " + white + " " + green + " " + yellow + " " + black + " " + reset
		lines[1] = red + "       " + white + " " + green + "   " + reset
		lines[2] = green + "            " + reset
		lines[3] = blue + "       " + white + " " + green + "   " + reset
		lines[4] = blue + "     " + white + " " + green + " " + yellow + " " + black + " " + reset
	case "KR", "KOR":
		lines[0] = white + " " + black + " " + white + "          " + black + " " + white + " " + reset
		lines[1] = white + "   " + red + "    " + white + "     " + reset
		lines[2] = white + "   " + red + "  " + blue + "  " + white + "     " + reset
		lines[3] = white + "       " + blue + "    " + white + "   " + reset
		lines[4] = white + " " + black + " " + white + "          " + black + " " + white + " " + reset
	case "JP", "JPN":
		lines[0] = white + "            " + reset
		lines[1] = white + "    " + red + "    " + white + "    " + reset
		lines[2] = white + "   " + red + "      " + white + "   " + reset
		lines[3] = white + "    " + red + "    " + white + "    " + reset
		lines[4] = white + "            " + reset
	case "CH", "SUI":
		lines[0] = red + "            " + reset
		lines[1] = red + "     " + white + "  " + red + "     " + reset
		lines[2] = red + "   " + white + "      " + red + "   " + reset
		lines[3] = red + "     " + white + "  " + red + "     " + reset
		lines[4] = red + "            " + reset
	case "UY", "URU":
		lines[0] = yellow + "   " + blue + "         " + reset
		lines[1] = yellow + "   " + white + "         " + reset
		lines[2] = blue + "            " + reset
		lines[3] = white + "            " + reset
		lines[4] = blue + "            " + reset
	case "CO", "COL":
		lines[0] = yellow + "            " + reset
		lines[1] = yellow + "            " + reset
		lines[2] = yellow + "            " + reset
		lines[3] = blue + "            " + reset
		lines[4] = red + "            " + reset
	case "SE", "SWE":
		for i := 0; i < 5; i++ {
			if i == 2 {
				lines[i] = yellow + "            " + reset
			} else {
				lines[i] = blue + "   " + yellow + "  " + blue + "       " + reset
			}
		}
	case "MA", "MAR":
		lines[0] = red + "            " + reset
		lines[1] = red + "     " + green + "  " + red + "     " + reset
		lines[2] = red + "    " + green + "    " + red + "    " + reset
		lines[3] = red + "     " + green + "  " + red + "     " + reset
		lines[4] = red + "            " + reset
	case "HR", "CRO":
		lines[0] = red + "            " + reset
		lines[1] = red + "     " + white + "  " + red + "     " + reset
		lines[2] = white + "            " + reset
		lines[3] = blue + "            " + reset
		lines[4] = blue + "            " + reset
	case "PL", "POL":
		lines[0] = white + "            " + reset
		lines[1] = white + "            " + reset
		lines[2] = red + "            " + reset
		lines[3] = red + "            " + reset
		lines[4] = red + "            " + reset
	case "UA", "UKR":
		lines[0] = blue + "            " + reset
		lines[1] = blue + "            " + reset
		lines[2] = yellow + "            " + reset
		lines[3] = yellow + "            " + reset
		lines[4] = yellow + "            " + reset
	case "SA", "KSA":
		lines[0] = green + "            " + reset
		lines[1] = green + "            " + reset
		lines[2] = green + "  " + white + "        " + green + "  " + reset
		lines[3] = green + "            " + reset
		lines[4] = green + "            " + reset
	case "DK", "DEN":
		for i := 0; i < 5; i++ {
			if i == 2 {
				lines[i] = white + "            " + reset
			} else {
				lines[i] = red + "   " + white + "  " + red + "       " + reset
			}
		}
	case "IR", "IRN":
		lines[0] = green + "            " + reset
		lines[1] = green + "            " + reset
		lines[2] = white + "     " + red + "  " + white + "     " + reset
		lines[3] = red + "            " + reset
		lines[4] = red + "            " + reset
	case "QA", "QAT":
		for i := 0; i < 5; i++ {
			if i%2 == 0 {
				lines[i] = white + "   " + maroon + "         " + reset
			} else {
				lines[i] = white + "    " + maroon + "        " + reset
			}
		}
	default:
		grey := "\033[48;5;244m"
		lightGrey := "\033[48;5;250m"
		lines[0] = grey + "            " + reset
		lines[1] = lightGrey + "            " + reset
		codeStr := fmt.Sprintf("%-12s", isoCode)
		if len(codeStr) > 12 {
			codeStr = codeStr[:12]
		}
		lines[2] = grey + "\033[38;5;16m" + codeStr + reset
		lines[3] = lightGrey + "            " + reset
		lines[4] = grey + "            " + reset
	}
	return lines
}

func drawGoalsBox(score int) []string {
	scoreStr := fmt.Sprintf("%d", score)
	padding := (7 - len(scoreStr)) / 2
	leftPad := strings.Repeat(" ", padding)
	rightPad := strings.Repeat(" ", 7-len(scoreStr)-padding)

	boldWhite := "\033[1;37m"
	reset := "\033[0m"

	return []string{
		"┌───────┐",
		fmt.Sprintf("│%s%s%s%s%s│", leftPad, boldWhite, scoreStr, reset, rightPad),
		"└───────┘",
	}
}

func drawScorers(homeScorers, awayScorers []string) {
	maxLines := len(homeScorers)
	if len(awayScorers) > maxLines {
		maxLines = len(awayScorers)
	}
	if maxLines == 0 {
		return
	}

	fmt.Print("\r\n      Scorers:                                  Scorers:\r\n")
	for i := 0; i < maxLines; i++ {
		hScorer := ""
		if i < len(homeScorers) {
			hScorer = "- " + homeScorers[i]
		}
		aScorer := ""
		if i < len(awayScorers) {
			aScorer = "- " + awayScorers[i]
		}

		fmt.Printf("      %-22s     %s\r\n", hScorer, aScorer)
	}
}

func centerString(s string, width int) string {
	if len(s) >= width {
		return s[:width]
	}
	padding := (width - len(s)) / 2
	left := strings.Repeat(" ", padding)
	right := strings.Repeat(" ", width-len(s)-padding)
	return left + s + right
}

func randomScorer(isoCode string) string {
	isoCode = strings.ToUpper(isoCode)
	scorers := map[string][]string{
		"MX": {"S. Giménez", "H. Lozano", "E. Álvarez", "U. Antuna", "L. Romo"},
		"US": {"C. Pulisic", "F. Balogun", "T. Weah", "W. McKennie", "G. Reyna"},
		"CA": {"J. David", "A. Davies", "T. Buchanan", "C. Larin", "I. Koné"},
		"BR": {"Vinícius Jr.", "Rodrygo", "Neymar Jr.", "Richarlison", "Lucas Paquetá"},
		"AR": {"L. Messi", "J. Álvarez", "L. Martínez", "E. Fernández", "A. Mac Allister"},
		"FR": {"K. Mbappé", "A. Griezmann", "O. Dembélé", "R. Kolo Muani", "M. Thuram"},
		"DE": {"J. Musiala", "F. Wirtz", "K. Havertz", "L. Sané", "N. Füllkrug"},
		"ES": {"Pedri", "Gavi", "Álvaro Morata", "Nico Williams", "Lamine Yamal"},
		"PT": {"C. Ronaldo", "Bruno Fernandes", "João Félix", "Rafael Leão", "Bernardo Silva"},
		"IT": {"F. Chiesa", "N. Barella", "L. Pellegrini", "G. Scamacca", "M. Retegui"},
		"GB": {"H. Kane", "J. Bellingham", "B. Saka", "P. Foden", "M. Rashford"},
		"EN": {"H. Kane", "J. Bellingham", "B. Saka", "P. Foden", "Declan Rice"},
		"NL": {"C. Gakpo", "M. Depay", "X. Simons", "D. Malen", "W. Weghorst"},
		"HR": {"A. Kramarić", "L. Modrić", "M. Kovačić", "I. Perišić", "M. Pašalić"},
		"BE": {"R. Lukaku", "K. De Bruyne", "L. Trossard", "J. Doku", "Y. Tielemans"},
		"UY": {"D. Núñez", "L. Suárez", "F. Valverde", "F. Pellistri", "N. de la Cruz"},
		"CO": {"L. Díaz", "J. Rodríguez", "R. Borré", "J. Arias", "Y. Asprilla"},
		"MA": {"Y. En-Nesyri", "H. Ziyech", "A. El Kaabi", "B. Díaz", "A. Ounahi"},
		"ZA": {"P. Tau", "T. Zwane", "E. Makgopa", "T. Morena", "M. Mokoena"},
		"KR": {"Son Heung-min", "Hwang Hee-chan", "Lee Kang-in", "Cho Gue-sung", "Lee Jae-sung"},
		"JP": {"K. Mitoma", "T. Minamino", "A. Ueda", "R. Doan", "T. Kubo"},
		"CH": {"B. Embolo", "X. Shaqiri", "Z. Amdouni", "R. Freuler", "G. Xhaka"},
	}

	list, exists := scorers[isoCode]
	if !exists || len(list) == 0 {
		list = []string{"J. Smith", "M. Rossi", "A. Silva", "K. Tanaka", "L. Müller"}
	}
	return list[rand.Intn(len(list))]
}

func parseScorers(s string) []string {
	if s == "null" || s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	var result []string
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// Data fetching and loading logic
func loadData() ([]Match, map[string]Team, map[string]Stadium, error) {
	matches, err := fetchMatches()
	if err != nil {
		matches, err = loadMatchesLocal()
		if err != nil {
			return nil, nil, nil, fmt.Errorf("failed to load matches: %v", err)
		}
	}

	teams, err := fetchTeams()
	if err != nil {
		teams, err = loadTeamsLocal()
		if err != nil {
			return nil, nil, nil, fmt.Errorf("failed to load teams: %v", err)
		}
	}

	stadiums, err := fetchStadiums()
	if err != nil {
		stadiums, err = loadStadiumsLocal()
		if err != nil {
			return nil, nil, nil, fmt.Errorf("failed to load stadiums: %v", err)
		}
	}

	teamMap := make(map[string]Team)
	for _, t := range teams {
		teamMap[t.ID] = t
	}

	stadiumMap := make(map[string]Stadium)
	for _, s := range stadiums {
		stadiumMap[s.ID] = s
	}

	for i := range matches {
		hTeam, hExists := teamMap[matches[i].HomeTeamID]
		if hExists {
			matches[i].HomeTeamName = hTeam.NameEn
			matches[i].HomeTeamISO = hTeam.Iso2
		} else {
			matches[i].HomeTeamName = "Unknown (" + matches[i].HomeTeamID + ")"
		}

		aTeam, aExists := teamMap[matches[i].AwayTeamID]
		if aExists {
			matches[i].AwayTeamName = aTeam.NameEn
			matches[i].AwayTeamISO = aTeam.Iso2
		} else {
			matches[i].AwayTeamName = "Unknown (" + matches[i].AwayTeamID + ")"
		}
	}

	return matches, teamMap, stadiumMap, nil
}

func fetchMatches() ([]Match, error) {
	client := &http.Client{Timeout: 4 * time.Second}
	resp, err := client.Get("https://raw.githubusercontent.com/rezarahiminia/worldcup2026/main/football.matches.json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var m []Match
	err = json.NewDecoder(resp.Body).Decode(&m)
	return m, err
}

func fetchTeams() ([]Team, error) {
	client := &http.Client{Timeout: 4 * time.Second}
	resp, err := client.Get("https://raw.githubusercontent.com/rezarahiminia/worldcup2026/main/football.teams.json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var t []Team
	err = json.NewDecoder(resp.Body).Decode(&t)
	return t, err
}

func fetchStadiums() ([]Stadium, error) {
	client := &http.Client{Timeout: 4 * time.Second}
	resp, err := client.Get("https://raw.githubusercontent.com/rezarahiminia/worldcup2026/main/football.stadiums.json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var s []Stadium
	err = json.NewDecoder(resp.Body).Decode(&s)
	return s, err
}

func findLocalFile(baseName string) ([]byte, error) {
	paths := []string{
		"temp_worldcup/" + baseName,
		"worldcup/temp_worldcup/" + baseName,
		"../temp_worldcup/" + baseName,
	}
	var lastErr error
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err == nil {
			return data, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

func loadMatchesLocal() ([]Match, error) {
	data, err := findLocalFile("football.matches.json")
	if err != nil {
		return nil, err
	}
	var m []Match
	err = json.Unmarshal(data, &m)
	return m, err
}

func loadTeamsLocal() ([]Team, error) {
	data, err := findLocalFile("football.teams.json")
	if err != nil {
		return nil, err
	}
	var t []Team
	err = json.Unmarshal(data, &t)
	return t, err
}

func loadStadiumsLocal() ([]Stadium, error) {
	data, err := findLocalFile("football.stadiums.json")
	if err != nil {
		return nil, err
	}
	var s []Stadium
	err = json.Unmarshal(data, &s)
	return s, err
}
