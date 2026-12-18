package t3client

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// uploadPrefix is the path T3 0.1.16's t3_attachment_prepare_upload returns
// as relativeUrl: /api/attachments/upload/<signed>.
const uploadPrefix = "/api/attachments/upload/"

// Upload POSTs body to the user's own T3 at its loopback base plus
// relativeURL, the relativeUrl t3_attachment_prepare_upload returned. The
// uploadUrl beside it may carry the public origin, so it is never used. T3
// checks the body length against the sizeBytes it was prepared with. The
// call counts in tl_t3_calls_total as tool "attachment_upload".
func (c *Client) Upload(ctx context.Context, user, relativeURL, contentType string, body []byte) error {
	ctx, cancel := c.withTimeout(ctx)
	defer cancel()
	err := c.upload(ctx, user, relativeURL, contentType, body)
	c.record(user, "attachment_upload", err)
	return err
}

func (c *Client) upload(ctx context.Context, user, relativeURL, contentType string, body []byte) error {
	if !strings.HasPrefix(relativeURL, uploadPrefix) {
		return fmt.Errorf("t3client: upload path %q is not under %s", relativeURL, uploadPrefix)
	}
	base, err := c.cfg.Locator.BaseURL(user)
	if err != nil {
		return err
	}
	tok, err := c.cfg.Credentials.Token(ctx, user, base)
	if err != nil {
		return &AuthError{err}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+relativeURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", contentType)
	// The URL is signed on its own; the bearer is harmless if T3 ignores it.
	req.Header.Set("authorization", "Bearer "+tok)
	resp, err := httpClient(c.cfg.HTTP).Do(req)
	if err != nil {
		return fmt.Errorf("t3client: %w", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode/100 != 2 {
		return &HTTPError{resp.StatusCode, errorMessage(b)}
	}
	return nil
}
