package tkeapply

import (
	"encoding/json"
	"errors"
	"strconv"
)

const egressEIPChargeType = "TRAFFIC_POSTPAID_BY_HOUR"

// NormalizeEgressEIPAttributes emits only the two admitted provider attributes.
func NormalizeEgressEIPAttributes(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	invalid := errors.New("egress EIP requires only InternetChargeType TRAFFIC_POSTPAID_BY_HOUR and integer InternetMaxBandwidthOut in 1..200")
	var attrs map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &attrs); err != nil || len(attrs) != 2 {
		return "", invalid
	}
	var mode string
	if json.Unmarshal(attrs["InternetChargeType"], &mode) != nil || mode != egressEIPChargeType {
		return "", invalid
	}
	bandwidth, err := strconv.Atoi(string(attrs["InternetMaxBandwidthOut"]))
	if err != nil || bandwidth < 1 || bandwidth > 200 {
		return "", invalid
	}
	return `{"InternetChargeType":"` + mode + `","InternetMaxBandwidthOut":` + strconv.Itoa(bandwidth) + "}", nil
}
