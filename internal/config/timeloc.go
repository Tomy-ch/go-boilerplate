package config

import "time"

// NewTimeLocation は、OS 設定のタイムゾーンから time.Location を構築します。
// IANA タイムゾーンデータベースで解決できない値が設定されている場合は ErrInvalidTimeZone を返します。
func NewTimeLocation(osCfg OperatingSystemConfig) (*time.Location, error) {
	loc, err := time.LoadLocation(osCfg.TimeZone())
	if err != nil {
		return nil, ErrInvalidTimeZone
	}
	return loc, nil
}
