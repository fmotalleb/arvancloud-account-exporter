package main

import (
	"context"
	"errors"
	"regexp"
	"strings"

	"github.com/prometheus/client_golang/prometheus"
)

const walletURL = "https://napi.arvancloud.ir/resid/v1/wallets/me"

var currencyCode = regexp.MustCompile(`^[A-Z]{3}$`)

func collectWallet(ctx context.Context, api *apiScrape, account string) (prometheus.Metric, error) {
	payload, err := api.json(ctx, walletURL)
	if err != nil {
		return nil, err
	}
	value, ok := number(lookup(payload, "data.totalBalance"))
	if !ok {
		value, ok = number(lookup(payload, "data.total_balance"))
	}
	if !ok {
		return nil, errors.New("wallet response has no valid balance")
	}
	negative, _ := lookup(payload, "data.isNegative").(bool)
	negativeSnake, _ := lookup(payload, "data.is_negative").(bool)
	if (negative || negativeSnake) && value > 0 {
		value = -value
	}

	payload, err = api.json(ctx, walletURL+"/currency")
	if err != nil {
		return nil, err
	}
	currency := strings.ToUpper(firstString(payload, "data.currency"))
	if !currencyCode.MatchString(currency) {
		return nil, errors.New("wallet response has no valid currency")
	}
	return prometheus.MustNewConstMetric(walletBalance, prometheus.GaugeValue, value, account, currency), nil
}
