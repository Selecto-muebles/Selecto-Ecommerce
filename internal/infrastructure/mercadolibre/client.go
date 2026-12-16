// Package mercadolibre reads the sales of one seller. It never writes.
package mercadolibre

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var (
	// ErrGrantLost means the seller has to connect the account again.
	ErrGrantLost = errors.New("mercado libre no longer accepts this connection")
	ErrNotFound  = errors.New("mercado libre resource not found")
	ErrThrottled = errors.New("mercado libre asked to slow down")
)

type Client struct {
	API, Login                          string
	ClientID, ClientSecret, RedirectURL string
	HTTP                                *http.Client
}

type Token struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	UserID       int64  `json:"user_id"`
}

type Order struct {
	ID          int64     `json:"id"`
	Status      string    `json:"status"`
	DateCreated time.Time `json:"date_created"`
	DateClosed  time.Time `json:"date_closed"`
	TotalAmount float64   `json:"total_amount"`
	CurrencyID  string    `json:"currency_id"`
	Shipping    struct {
		ID int64 `json:"id"`
	} `json:"shipping"`
	Payments []struct {
		Refunded float64 `json:"transaction_amount_refunded"`
	} `json:"payments"`
	Items []struct {
		Item struct {
			ID          string `json:"id"`
			Title       string `json:"title"`
			SellerSKU   string `json:"seller_sku"`
			CustomField string `json:"seller_custom_field"`
			VariationID int64  `json:"variation_id"`
		} `json:"item"`
		Quantity  int      `json:"quantity"`
		UnitPrice float64  `json:"unit_price"`
		SaleFee   *float64 `json:"sale_fee"`
	} `json:"order_items"`
}

func (c *Client) AuthorizationURL(state string) string {
	return c.Login + "?" + url.Values{"response_type": {"code"}, "client_id": {c.ClientID}, "redirect_uri": {c.RedirectURL}, "state": {state}}.Encode()
}

func (c *Client) Exchange(ctx context.Context, code string) (Token, error) {
	return c.token(ctx, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {c.RedirectURL}})
}

// Refresh spends the refresh token: it works once and returns the next one.
func (c *Client) Refresh(ctx context.Context, refreshToken string) (Token, error) {
	return c.token(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refreshToken}})
}

func (c *Client) token(ctx context.Context, values url.Values) (Token, error) {
	values.Set("client_id", c.ClientID)
	values.Set("client_secret", c.ClientSecret)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.API+"/oauth/token", strings.NewReader(values.Encode()))
	if err != nil {
		return Token{}, err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var token Token
	if err := c.do(request, &token); err != nil {
		return Token{}, err
	}
	if token.AccessToken == "" || token.RefreshToken == "" || token.UserID <= 0 || token.ExpiresIn <= 0 {
		return Token{}, errors.New("mercado libre returned incomplete credentials; the application needs offline access")
	}
	return token, nil
}

func (c *Client) get(ctx context.Context, accessToken, path string, query url.Values, out any) error {
	target := c.API + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+accessToken)
	request.Header.Set("x-format-new", "true")
	request.Header.Set("X-Costs-New", "true")
	return c.do(request, out)
}

func (c *Client) do(request *http.Request, out any) error {
	request.Header.Set("Accept", "application/json")
	response, err := c.HTTP.Do(request)
	if err != nil {
		// The transport error carries the address, which has no secrets, but
		// not the body, where the credentials travel.
		return fmt.Errorf("mercado libre unreachable: %w", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		return err
	}
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return json.Unmarshal(body, out)
	}
	var failure struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(body, &failure)
	switch {
	case response.StatusCode == http.StatusTooManyRequests:
		return ErrThrottled
	case response.StatusCode == http.StatusUnauthorized || failure.Error == "invalid_grant" || failure.Error == "unauthorized_client":
		return ErrGrantLost
	case response.StatusCode == http.StatusNotFound:
		return ErrNotFound
	}
	return fmt.Errorf("mercado libre answered %d (%.60q)", response.StatusCode, failure.Error)
}

func (c *Client) Nickname(ctx context.Context, accessToken string) (string, error) {
	var user struct {
		Nickname string `json:"nickname"`
	}
	err := c.get(ctx, accessToken, "/users/me", nil, &user)
	return user.Nickname, err
}

const PageSize = 50

// Orders returns one page. dateField is date_created or date_last_updated.
func (c *Client) Orders(ctx context.Context, accessToken, sellerID, dateField string, from, to time.Time, offset int) ([]Order, int, error) {
	var page struct {
		Results []Order `json:"results"`
		Paging  struct {
			Total int `json:"total"`
		} `json:"paging"`
	}
	const layout = "2006-01-02T15:04:05.000Z07:00"
	err := c.get(ctx, accessToken, "/orders/search", url.Values{
		"seller": {sellerID}, "sort": {"date_asc"}, "limit": {strconv.Itoa(PageSize)}, "offset": {strconv.Itoa(offset)},
		"order." + dateField + ".from": {from.UTC().Format(layout)}, "order." + dateField + ".to": {to.UTC().Format(layout)},
	}, &page)
	return page.Results, page.Paging.Total, err
}

func (c *Client) Order(ctx context.Context, accessToken string, id int64) (Order, error) {
	var order Order
	err := c.get(ctx, accessToken, "/orders/"+strconv.FormatInt(id, 10), nil, &order)
	return order, err
}

// ShippingCost returns what the seller paid for the shipment.
func (c *Client) ShippingCost(ctx context.Context, accessToken string, shipmentID int64) (float64, error) {
	var costs struct {
		Senders []struct {
			Cost *float64 `json:"cost"`
		} `json:"senders"`
	}
	if err := c.get(ctx, accessToken, fmt.Sprintf("/shipments/%d/costs", shipmentID), nil, &costs); err != nil {
		return 0, err
	}
	if len(costs.Senders) == 0 || costs.Senders[0].Cost == nil {
		return 0, ErrNotFound
	}
	return *costs.Senders[0].Cost, nil
}
