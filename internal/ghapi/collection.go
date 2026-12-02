package ghapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
)

// ArrayCollection requires a bare JSON array, rather than guessing an envelope.
const ArrayCollection = "@array"

// CollectionReader preserves the expected API envelope through paging and memo
// replay. An arbitrary empty array is not evidence that a resource is absent.
type CollectionReader interface {
	GetPagedCollection(context.Context, string, string, func(json.RawMessage) error) error
}

func GetPagedCollection(ctx context.Context, c Client, path, collection string, each func(json.RawMessage) error) error {
	reader, ok := c.(CollectionReader)
	if !ok {
		return errors.New("github: named collection protocol unavailable")
	}
	return reader.GetPagedCollection(ctx, path, collection, each)
}
func (c *client) GetPagedCollection(ctx context.Context, path, collection string, each func(json.RawMessage) error) error {
	if collection == "" {
		return errors.New("github: collection name required")
	}
	return c.getPaged(ctx, path, collection, each)
}
func collectionItems(body []byte, collection string) ([]json.RawMessage, error) {
	if collection == "" {
		return items(body)
	}
	if collection == ArrayCollection {
		raw := bytes.TrimSpace(body)
		if len(raw) == 0 || raw[0] != '[' {
			return nil, errors.New("github: expected bare array unavailable")
		}
		var result []json.RawMessage
		if err := json.Unmarshal(raw, &result); err != nil {
			return nil, err
		}
		return result, nil
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, err
	}
	raw, ok := envelope[collection]
	if !ok || len(bytes.TrimSpace(raw)) == 0 || bytes.TrimSpace(raw)[0] != '[' {
		return nil, errors.New("github: expected named collection array unavailable")
	}
	var result []json.RawMessage
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	return result, nil
}
func (m *Memo) GetPagedCollection(ctx context.Context, path, collection string, each func(json.RawMessage) error) error {
	e := m.entry("COLLECTION " + collection + " " + path)
	e.once.Do(func() {
		e.err = GetPagedCollection(ctx, m.c, path, collection, func(raw json.RawMessage) error {
			e.items = append(e.items, append(json.RawMessage{}, raw...))
			return nil
		})
	})
	if e.err != nil {
		return e.err
	}
	for _, raw := range e.items {
		if err := each(raw); err != nil {
			return err
		}
	}
	return nil
}
