package main

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// Notifier makes the "ding": a system sound + toast on the PC, a question box on the PC (hardened mode),
// and an optional phone push (ntfy).
type Notifier struct {
	app  *App
	hook func(ap *Approval, reminder bool) // tests replace the whole thing
	info func(title, body string)
	sink func(title, body, url string, sound bool) // where sound+toast go (the worker, in hardened mode)
}

const toastScript = `
$ErrorActionPreference = 'SilentlyContinue'
try {
  if ($env:MIRROR_SOUNDFILE) { (New-Object System.Media.SoundPlayer $env:MIRROR_SOUNDFILE).PlaySync() }
  elseif ($env:MIRROR_SOUND -eq '1') { 1..2 | ForEach-Object { [System.Media.SystemSounds]::Exclamation.Play(); Start-Sleep -Milliseconds 500 } }
} catch {}
[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null
[Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType = WindowsRuntime] | Out-Null
$t = [Security.SecurityElement]::Escape($env:MIRROR_TITLE)
$b = [Security.SecurityElement]::Escape($env:MIRROR_BODY)
$u = [Security.SecurityElement]::Escape($env:MIRROR_URL)
$xml = New-Object Windows.Data.Xml.Dom.XmlDocument
$launch = ''
$actions = '<actions><action content="Dismiss" arguments="dismiss" activationType="system"/></actions>'
if ($u) {
  $launch = 'activationType="protocol" launch="' + $u + '"'
  $actions = '<actions><action content="Open" arguments="' + $u + '" activationType="protocol"/><action content="Dismiss" arguments="dismiss" activationType="system"/></actions>'
}
$xml.LoadXml('<toast ' + $launch + ' scenario="reminder"><visual><binding template="ToastGeneric"><text>' + $t + '</text><text>' + $b + '</text></binding></visual>' + $actions + '<audio silent="true"/></toast>')
$toast = [Windows.UI.Notifications.ToastNotification]::new($xml)
$app = '{1AC14E77-02E7-4E5D-B744-2EB1AE5198B7}\WindowsPowerShell\v1.0\powershell.exe'
[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier($app).Show($toast)
`

func (n *Notifier) Approval(ap *Approval, reminder bool) {
	if n.hook != nil {
		n.hook(ap, reminder)
		return
	}
	c := n.app.cfg()
	title := "Mirror needs your OK"
	if reminder {
		title = "Reminder: Mirror still needs your OK"
	}
	url := n.app.approveURL(ap, false)
	if c.Hardened {
		url = n.app.adminURL() // hardened: no approval secret ever appears in a toast
	}
	n.app.audit.Log("notify", map[string]any{"approval": ap.ID, "reminder": reminder})
	n.local(c, title, ap.Summary, url, true)
	n.phone(c, title, ap.Summary, ap)
	if c.Hardened && !reminder && ap.ID != "test" {
		go n.app.askOnPC(ap)
	}
}

func (n *Notifier) Info(title, body string) {
	if n.info != nil {
		n.info(title, body)
		return
	}
	c := n.app.cfg()
	n.local(c, title, body, n.app.adminURL(), false)
	n.phone(c, title, body, nil)
}

func (n *Notifier) local(c *Config, title, body, url string, sound bool) {
	sound = sound && c.Sound
	if n.sink != nil {
		n.sink(title, body, url, sound)
		return
	}
	n.osLocal(title, body, url, sound, c.SoundFile)
}

// osLocal plays the sound and shows the toast in the CURRENT process's session.
func (n *Notifier) osLocal(title, body, url string, sound bool, soundFile string) {
	if runtime.GOOS == "windows" {
		cmd := quietCommand("powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", "-")
		cmd.Stdin = strings.NewReader(toastScript)
		env := append(os.Environ(), "MIRROR_TITLE="+title, "MIRROR_BODY="+body, "MIRROR_URL="+url, "MIRROR_SOUNDFILE="+soundFile)
		if sound {
			env = append(env, "MIRROR_SOUND=1")
		}
		cmd.Env = env
		_ = cmd.Start()
		go cmd.Wait()
		return
	}
	if p, err := exec.LookPath("notify-send"); err == nil {
		_ = quietCommand(p, title, body).Start()
	}
	fmt.Fprintf(os.Stderr, "\a[mirror] %s: %s\n", title, body)
}

func asciiHeader(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 32 || r > 126 {
			return -1
		}
		return r
	}, s)
}

// phone sends a push through ntfy (works with the free ntfy app: vibrates the phone).
func (n *Notifier) phone(c *Config, title, body string, ap *Approval) {
	if c.NtfyTopic == "" {
		return
	}
	req, err := http.NewRequest("POST", strings.TrimRight(c.NtfyServer, "/")+"/"+c.NtfyTopic, strings.NewReader(truncate(body, 200)))
	if err != nil {
		return
	}
	req.Header.Set("Title", asciiHeader(title))
	req.Header.Set("Priority", "high")
	req.Header.Set("Tags", "bell")
	if ap != nil {
		if u := n.app.approveURL(ap, true); u != "" {
			req.Header.Set("Click", u)
			req.Header.Set("Actions", "view, Review, "+u)
		}
	}
	cl := &http.Client{Timeout: 10 * time.Second}
	go func() {
		if resp, err := cl.Do(req); err == nil {
			resp.Body.Close()
		}
	}()
}
