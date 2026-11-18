package install

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/transport"
)

// notifications are InstallationManager's notifiablePackages: the installed packages by notification
// URL, both in the order they were first marked.
type notifications struct {
	urls     []string
	packages map[string][]packages.Interface
}

// downloadNotice is one package of a batch notification, with its fields in Composer's order.
type downloadNotice struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	// Downloaded is only sent to Packagist: the downloaded size, or false for a cached package.
	Downloaded any `json:"downloaded,omitempty"`
}

// markForNotification is InstallationManager::markForNotification.
func (m *Manager) markForNotification(pkg packages.Interface) {
	target := pkg.Data().NotificationURL
	if target == nil {
		return
	}
	if m.notify.packages == nil {
		m.notify.packages = map[string][]packages.Interface{}
	}
	marked, seen := m.notify.packages[*target]
	if !seen {
		m.notify.urls = append(m.notify.urls, *target)
	}
	for i, other := range marked {
		if other.Name() == pkg.Name() {
			marked[i] = pkg
			return
		}
	}
	m.notify.packages[*target] = append(marked, pkg)
}

// Notification is one notify-on-install POST.
type Notification struct {
	URL     string        `json:"url"`
	Headers []string      `json:"headers"`
	Body    []byte        `json:"body"`
	Timeout time.Duration `json:"timeout"`
}

// NotifyInstalls is InstallationManager::notifyInstalls: one POST per notification URL, sent together,
// with every failure ignored. Detach can take them over, so the install need not wait for them.
func (m *Manager) NotifyInstalls() {
	defer func() { m.notify = notifications{} }()
	if m.Dists == nil || m.Dists.HTTP == nil {
		return
	}
	list := m.notifications()
	if len(list) == 0 || m.Detach != nil && m.Detach(list) {
		return
	}
	SendNotifications(m.context(), m.Dists.HTTP, list)
}

// notifications builds the POSTs for the packages marked so far.
func (m *Manager) notifications() []Notification {
	var list []Notification
	for _, repoURL := range m.notify.urls {
		marked := m.notify.packages[repoURL]
		// The per-package API is deprecated, and Composer still serves it.
		if strings.Contains(repoURL, "%package%") {
			for _, pkg := range marked {
				params := url.Values{"version": {pkg.PrettyVersion()}, "version_normalized": {pkg.Version()}}
				list = append(list, Notification{
					URL:     strings.ReplaceAll(repoURL, "%package%", pkg.PrettyName()),
					Headers: []string{"Content-type: application/x-www-form-urlencoded"}, Body: []byte(params.Encode()),
					Timeout: 3 * time.Second,
				})
			}
			continue
		}
		downloads := make([]downloadNotice, 0, len(marked))
		for _, pkg := range marked {
			notification := downloadNotice{Name: pkg.PrettyName(), Version: pkg.Version()}
			if strings.Contains(repoURL, "packagist.org/") {
				notification.Downloaded = false
				if size, ok := m.Dists.DownloadedSize(pkg.Name()); ok {
					notification.Downloaded = size
				}
			}
			downloads = append(downloads, notification)
		}
		body, err := json.Marshal(struct {
			Downloads []downloadNotice `json:"downloads"`
		}{downloads})
		if err != nil {
			continue
		}
		list = append(list, Notification{URL: repoURL, Headers: []string{"Content-Type: application/json"}, Body: body, Timeout: 6 * time.Second})
	}
	return list
}

// SendNotifications sends the POSTs together and waits for them, ignoring every failure.
func SendNotifications(ctx context.Context, http *transport.Downloader, list []Notification) {
	var wg sync.WaitGroup
	for _, n := range list {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, n.Timeout)
			defer cancel()
			_, _ = http.Get(ctx, n.URL, transport.Options{Method: "POST", NoAuthRetry: true, Headers: n.Headers, Body: n.Body})
		})
	}
	wg.Wait()
}
