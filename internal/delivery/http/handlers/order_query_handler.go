package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"

	"Selecto-Ecommerce/internal/infrastructure/database"
	"Selecto-Ecommerce/internal/shared/apperrors"
	"Selecto-Ecommerce/internal/shared/utils"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
)

func GetOrderHandler(db *database.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		orderID, err := utils.DecodeID(c.Param("id"))
		if err != nil || orderID <= 0 {
			apperrors.BadRequest(c, "invalid order id")
			return
		}

		emailValue, _ := c.Get("email")
		roleValue, _ := c.Get("role")
		email := fmt.Sprint(emailValue)
		role := fmt.Sprint(roleValue)

		order, err := fetchOrder(c, db, orderID, email, role == "admin")
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				apperrors.JSON(c, http.StatusNotFound, apperrors.CodeNotFound, "order not found", nil)
				return
			}
			apperrors.Internal(c)
			return
		}

		c.JSON(http.StatusOK, order)
	}
}

// maxMyOrdersPage bounds one /my-orders answer; older orders are reached with
// ?offset=. The answer stays a plain array, newest first.
const maxMyOrdersPage = 100

func GetMyOrdersHandler(db *database.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		emailValue, _ := c.Get("email")
		email := fmt.Sprint(emailValue)
		limit := min(max(intQuery(c, "limit", maxMyOrdersPage), 1), maxMyOrdersPage)
		offset := max(intQuery(c, "offset", 0), 0)

		// One connection for the whole request: the order list is read and closed
		// before loading each shipment, so concurrent requests cannot drain the pool.
		conn, err := db.Pool.Acquire(c)
		if err != nil {
			apperrors.Internal(c)
			return
		}
		defer conn.Release()
		rows, err := conn.Query(
			c,
			`SELECT o.id, o.user_id, o.status, COALESCE(o.payment_status,''), o.total, o.shipping_fee, o.created_at
			 FROM orders o
			 JOIN users u ON u.id = o.user_id
			 WHERE u.email = $1
			 ORDER BY o.created_at DESC, o.id DESC
			 LIMIT $2 OFFSET $3`,
			email, limit, offset,
		)
		if err != nil {
			apperrors.Internal(c)
			return
		}
		orders := make([]OrderResponse, 0)
		orderIDs := make([]int, 0)
		for rows.Next() {
			var orderID int
			var order OrderResponse
			if err := rows.Scan(&orderID, &order.UserID, &order.Status, &order.PaymentStatus, &order.Total, &order.ShippingFee, &order.CreatedAt); err != nil {
				rows.Close()
				apperrors.Internal(c)
				return
			}
			order.ID = utils.EncodeID(orderID)
			order.Subtotal = orderSubtotal(order.Total, order.ShippingFee)
			orders = append(orders, order)
			orderIDs = append(orderIDs, orderID)
		}
		rows.Close()
		if rows.Err() != nil {
			apperrors.Internal(c)
			return
		}
		for index, orderID := range orderIDs {
			address, shipment, err := loadOrderShipping(c, conn, orderID)
			if err != nil {
				apperrors.Internal(c)
				return
			}
			orders[index].ShippingAddress = address
			orders[index].Shipment = shipment
		}

		c.JSON(http.StatusOK, orders)
	}
}

func fetchOrder(c *gin.Context, db *database.DB, orderID int, email string, allowAnyUser bool) (*OrderResponse, error) {
	query := `SELECT o.id, o.user_id, o.status, COALESCE(o.payment_status,''),
		(o.payment_id IS NOT NULL OR o.provider_payment_id IS NOT NULL), o.total, o.shipping_fee, o.created_at
		FROM orders o
		JOIN users u ON u.id = o.user_id
		WHERE o.id=$1`
	args := []interface{}{orderID}
	if !allowAnyUser {
		query += " AND u.email=$2"
		args = append(args, email)
	}

	var dbOrderID int
	var order OrderResponse
	var paymentRecorded bool
	err := db.Pool.QueryRow(c, query, args...).Scan(&dbOrderID, &order.UserID, &order.Status, &order.PaymentStatus, &paymentRecorded, &order.Total, &order.ShippingFee, &order.CreatedAt)
	if err != nil {
		return nil, err
	}
	order.PaymentRecorded = &paymentRecorded
	order.Subtotal = orderSubtotal(order.Total, order.ShippingFee)
	order.ID = utils.EncodeID(dbOrderID)
	order.ShippingAddress, order.Shipment, err = loadOrderShipping(c, db.Pool, orderID)
	if err != nil {
		return nil, err
	}

	rows, err := db.Pool.Query(
		c,
		`SELECT oi.id, oi.product_id, COALESCE(NULLIF(oi.product_name_snapshot, ''), p.name, 'Producto'), oi.quantity, oi.price,
			COALESCE(oi.original_unit_price, oi.price), oi.discount_percent, oi.selected_options
		 FROM order_items oi
		 LEFT JOIN products p ON p.id = oi.product_id
		 WHERE oi.order_id=$1
		 ORDER BY oi.id`,
		orderID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	order.Items = make([]OrderItemResponse, 0)
	for rows.Next() {
		var itemID int
		var productID int
		var item OrderItemResponse
		var selectedOptions []byte
		if err := rows.Scan(&itemID, &productID, &item.Name, &item.Quantity, &item.Price, &item.OriginalPrice, &item.DiscountPercent, &selectedOptions); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(selectedOptions, &item.SelectedOptions); err != nil {
			return nil, err
		}
		item.ID = utils.EncodeID(itemID)
		item.ProductID = utils.EncodeID(productID)
		item.Subtotal = item.Price * float64(item.Quantity)
		item.TotalSavings = (item.OriginalPrice - item.Price) * float64(item.Quantity)
		order.Items = append(order.Items, item)
	}

	return &order, rows.Err()
}

// orderSubtotal returns the products amount of an order. Orders created before
// shipping was charged have shipping_fee = 0, so their subtotal equals the total.
func orderSubtotal(total, shippingFee float64) float64 {
	return math.Round((total-shippingFee)*100) / 100
}
