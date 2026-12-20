package api

import (
	"context"
	"errors"
	"strings"

	"github.com/frankandreas/family-meal-planner/backend-go/internal/fetch"
	"github.com/frankandreas/family-meal-planner/backend-go/internal/jsonld"
)

// LinkPhotos is the PhotoFetcher of the app (photo_from_link): a link to a picture gives the picture, a link to a page
// the picture it shows when shared (jsonld.PageImage). Only public web servers (package fetch).
type LinkPhotos struct{ Fetcher *fetch.Fetcher }

// PhotoFromLink implements PhotoFetcher.
func (l LinkPhotos) PhotoFromLink(ctx context.Context, link string) ([]byte, error) {
	found, err := l.Fetcher.Get(ctx, link, fetch.Options{Accept: append([]string{"image/"}, fetch.PageTypes...)})
	if err != nil {
		return nil, linkError(err)
	}
	if !strings.HasPrefix(found.ContentType, "image/") {
		address, ok := jsonld.PageImage(found.Text(), found.URL)
		if !ok {
			return nil, ErrPhotoLink
		}
		if found, err = l.Fetcher.Get(ctx, address, fetch.Options{Accept: []string{"image/"}}); err != nil {
			return nil, linkError(err)
		}
	}
	return found.Body, nil
}

// linkError: a refused or failed fetch is a link that gave no picture; anything else (the caller gave up) is as it is.
func linkError(err error) error {
	if errors.Is(err, fetch.ErrRefused) || errors.Is(err, fetch.ErrFailed) {
		return ErrPhotoLink
	}
	return err
}
