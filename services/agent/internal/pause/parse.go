package pause

import (
	"encoding/xml"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	sudoRe   = regexp.MustCompile(`sudo\[\d+\]:\s+(\S+) : .*COMMAND=(\S+)(.*)$`)
	buttonRe = regexp.MustCompile(`systemd-logind\[\d+\]: (Power key pressed|Reboot key pressed)`)
)

// parseJournal reads lines of `journalctl -o short-unix` for who ended the
// system. Only what happened right before the end counts.
func parseJournal(out string, end time.Time) (cause, by string) {
	newest := 0.0 // journalctl turns the order around when it filters
	for _, line := range strings.Split(out, "\n") {
		stamp, _, _ := strings.Cut(line, " ")
		sec, err := strconv.ParseFloat(stamp, 64)
		if err != nil || end.Sub(time.UnixMilli(int64(sec*1000))).Abs() > 2*time.Minute || sec < newest {
			continue
		}
		before, who := cause, by
		if m := sudoRe.FindStringSubmatch(line); m != nil {
			switch name := path.Base(m[2]); name {
			case "reboot", "shutdown", "poweroff", "halt":
				cause, by = CauseCommand, m[1]
			case "systemctl":
				for _, arg := range strings.Fields(m[3]) {
					if arg == "reboot" || arg == "poweroff" || arg == "halt" {
						cause, by = CauseCommand, m[1]
					}
				}
			}
		} else if buttonRe.MatchString(line) {
			cause, by = CausePowerButton, ""
		} else if strings.Contains(line, "unattended-upgrade") && strings.Contains(line, "Rebooting") {
			cause, by = CauseUpdate, ""
		} else {
			continue
		}
		if cause != before || by != who {
			newest = sec
		}
	}
	return cause, by
}

type winEvent struct {
	System struct {
		Provider struct {
			Name string `xml:"Name,attr"`
		}
		EventID     int
		TimeCreated struct {
			SystemTime string `xml:"SystemTime,attr"`
		}
	}
	Data []struct {
		Name string `xml:"Name,attr"`
		Text string `xml:",chardata"`
	} `xml:"EventData>Data"`
}

// parseWindowsEvents reads the XML of wevtutil, newest first: 1074 is written
// when something ends Windows properly, 41 at the next start if nothing did.
func parseWindowsEvents(out string, from, to time.Time) (ending, bool) {
	dec := xml.NewDecoder(strings.NewReader(strings.ToValidUTF8(out, "?")))
	for {
		var e winEvent
		if err := dec.Decode(&e); err != nil {
			return ending{}, false
		}
		at, err := time.Parse(time.RFC3339Nano, e.System.TimeCreated.SystemTime)
		if err != nil || at.Before(from.Add(-2*time.Minute)) || at.After(to.Add(time.Minute)) {
			continue
		}
		switch {
		case e.System.EventID == 41 && e.System.Provider.Name == "Microsoft-Windows-Kernel-Power":
			return ending{}, true
		case e.System.EventID == 1074 && strings.EqualFold(e.System.Provider.Name, "User32"):
			end := ending{clean: true, cause: CauseCommand}
			for _, d := range e.Data {
				switch d.Name {
				case "param1":
					if updater(d.Text) {
						end.cause = CauseUpdate
					}
				case "param7":
					// DOMAIN\name; the system's own accounts say nothing.
					domain, name, ok := strings.Cut(d.Text, `\`)
					if ok && !strings.HasPrefix(domain, "NT ") && !strings.HasPrefix(domain, "NT-") {
						end.by = name
					}
				}
			}
			if end.cause == CauseUpdate {
				end.by = ""
			}
			return end, true
		}
	}
}

func updater(program string) bool {
	p := strings.ToLower(program)
	for _, name := range []string{"trustedinstaller.exe", "mousocoreworker.exe", "usoclient.exe", "wuauclt.exe", "musnotification"} {
		if strings.Contains(p, name) {
			return true
		}
	}
	return false
}
