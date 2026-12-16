// Package metaads talks to Meta's Graph API for one connected ad account.
package metaads

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var ErrGrantLost = errors.New("meta no longer accepts this connection")

// APIError is an answer from Meta that the operator can act on.
type APIError struct {
	Status  int
	Code    int
	Message string
}

func (err APIError) Error() string {
	return fmt.Sprintf("meta answered %d (code %d): %s", err.Status, err.Code, err.Message)
}

type Client struct {
	Graph, Login                  string
	AppID, AppSecret, RedirectURL string
	HTTP                          *http.Client
}

type Token struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int64  `json:"expires_in"`
}

const scopes = "ads_read,ads_management,business_management,pages_show_list,pages_read_engagement,pages_manage_ads"

func (c *Client) AuthorizationURL(state string) string {
	return c.Login + "?" + url.Values{"client_id": {c.AppID}, "redirect_uri": {c.RedirectURL}, "response_type": {"code"}, "state": {state}, "scope": {scopes}}.Encode()
}

// Exchange turns the one-time code into a token that lasts about 60 days.
func (c *Client) Exchange(ctx context.Context, code string) (Token, error) {
	short, err := c.oauth(ctx, url.Values{"redirect_uri": {c.RedirectURL}, "code": {code}})
	if err != nil {
		return Token{}, err
	}
	return c.Extend(ctx, short.AccessToken)
}

// Extend renews a token that is still valid. An expired one needs a new login.
func (c *Client) Extend(ctx context.Context, accessToken string) (Token, error) {
	token, err := c.oauth(ctx, url.Values{"grant_type": {"fb_exchange_token"}, "fb_exchange_token": {accessToken}})
	if err == nil && token.ExpiresIn <= 0 {
		token.ExpiresIn = int64((60 * 24 * time.Hour).Seconds())
	}
	return token, err
}

func (c *Client) oauth(ctx context.Context, values url.Values) (Token, error) {
	values.Set("client_id", c.AppID)
	values.Set("client_secret", c.AppSecret)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Graph+"/oauth/access_token", strings.NewReader(values.Encode()))
	if err != nil {
		return Token{}, err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var token Token
	if err := c.do(request, &token); err != nil {
		return Token{}, err
	}
	if token.AccessToken == "" {
		return Token{}, errors.New("meta returned no access token")
	}
	return token, nil
}

func (c *Client) proof(accessToken string) string {
	mac := hmac.New(sha256.New, []byte(c.AppSecret))
	mac.Write([]byte(accessToken))
	return hex.EncodeToString(mac.Sum(nil))
}

// Get and Post send the token in a header or body, never in the address: it
// would end up in logs.
func (c *Client) Get(ctx context.Context, accessToken, path string, query url.Values, out any) error {
	if query == nil {
		query = url.Values{}
	}
	query.Set("appsecret_proof", c.proof(accessToken))
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Graph+path+"?"+query.Encode(), nil)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+accessToken)
	return c.do(request, out)
}

func (c *Client) Post(ctx context.Context, accessToken, path string, values url.Values, out any) error {
	values.Set("access_token", accessToken)
	values.Set("appsecret_proof", c.proof(accessToken))
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Graph+path, strings.NewReader(values.Encode()))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return c.do(request, out)
}

func (c *Client) Delete(ctx context.Context, accessToken, path string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.Graph+path+"?appsecret_proof="+c.proof(accessToken), nil)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+accessToken)
	return c.do(request, &struct{}{})
}

func (c *Client) do(request *http.Request, out any) error {
	response, err := c.HTTP.Do(request)
	if err != nil {
		return fmt.Errorf("meta unreachable: %w", errors.Unwrap(err))
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 16<<20))
	if err != nil {
		return err
	}
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return json.Unmarshal(body, out)
	}
	var failure struct {
		Error struct {
			Message     string `json:"message"`
			UserMessage string `json:"error_user_msg"`
			Code        int    `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &failure)
	if failure.Error.Code == 190 || failure.Error.Code == 102 {
		return ErrGrantLost
	}
	message := failure.Error.UserMessage
	if message == "" {
		message = failure.Error.Message
	}
	if runes := []rune(message); len(runes) > 300 {
		message = string(runes[:300])
	}
	return APIError{Status: response.StatusCode, Code: failure.Error.Code, Message: message}
}

// All follows the cursors of a list. The "next" address is not used because it
// carries the token.
func All[T any](ctx context.Context, c *Client, accessToken, path string, query url.Values) ([]T, error) {
	items := []T{}
	for range 200 {
		var page struct {
			Data   []T `json:"data"`
			Paging struct {
				Cursors struct {
					After string `json:"after"`
				} `json:"cursors"`
				Next string `json:"next"`
			} `json:"paging"`
		}
		if err := c.Get(ctx, accessToken, path, query, &page); err != nil {
			return nil, err
		}
		items = append(items, page.Data...)
		if page.Paging.Next == "" || page.Paging.Cursors.After == "" {
			return items, nil
		}
		query.Set("after", page.Paging.Cursors.After)
	}
	return nil, errors.New("meta returned too many pages")
}
