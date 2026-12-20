package apitest

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/api"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/fetch/fetchtest"
)

// Page is what a link answers: its content type and body.
type Page struct {
	ContentType string
	Body        []byte
}

// Web is a fake web for photo links (the fetch of a later part stands behind the same interface): a picture's link gives
// the picture, a page's the picture it shows when shared (its og:image); anything else, and what isn't there, fails.
type Web struct {
	mu    sync.Mutex
	pages map[string]Page
	// Opened lists the links asked for, in order.
	Opened []string
}

// Pages is what a test puts pages on: a fake web (Web), or the real fetcher over a fake internet (NetWeb).
type Pages interface {
	// Add makes the link answer with the page.
	Add(link, contentType string, body []byte)
	// Links lists the links asked for, in order.
	Links() []string
}

// Links lists the links asked for, in order.
func (w *Web) Links() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.Opened...)
}

// NetWeb is the real fetcher's world: its pages are served by a fake internet that the dialler, the address checks, HTTP
// and TLS all run against (nothing leaves the process).
type NetWeb struct{ Net *fetchtest.Net }

// Add makes the link answer with the page.
func (n NetWeb) Add(link, contentType string, body []byte) {
	u, err := url.Parse(link)
	if err != nil {
		panic(err)
	}
	n.Net.Add(u.Hostname(), u.RequestURI(), fetchtest.Response{Header: map[string]string{"Content-Type": contentType}, Body: body})
}

// Links lists the links asked for, in order.
func (n NetWeb) Links() []string { return n.Net.Links() }

// Add makes the link answer with the page.
func (w *Web) Add(link, contentType string, body []byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.pages[link] = Page{ContentType: contentType, Body: body}
}

var ogImage = regexp.MustCompile(`<meta property="og:image" content="([^"]*)"`)

// PhotoFromLink implements api.PhotoFetcher.
func (w *Web) PhotoFromLink(_ context.Context, link string) ([]byte, error) {
	page, err := w.get(link)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(page.ContentType, "image/") {
		return page.Body, nil
	}
	found := ogImage.FindSubmatch(page.Body)
	if found == nil {
		return nil, api.ErrPhotoLink
	}
	base, err := url.Parse(link)
	if err != nil {
		return nil, api.ErrPhotoLink
	}
	ref, err := url.Parse(string(found[1]))
	if err != nil {
		return nil, api.ErrPhotoLink
	}
	image, err := w.get(base.ResolveReference(ref).String())
	if err != nil || !strings.HasPrefix(image.ContentType, "image/") {
		return nil, api.ErrPhotoLink
	}
	return image.Body, nil
}

func (w *Web) get(link string) (Page, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.Opened = append(w.Opened, link)
	page, ok := w.pages[link]
	if !ok {
		return Page{}, api.ErrPhotoLink
	}
	return page, nil
}
