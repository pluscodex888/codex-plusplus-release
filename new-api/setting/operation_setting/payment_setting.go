package operation_setting

import "github.com/QuantumNous/new-api/setting/config"

type PaymentSetting struct {
	AmountOptions       []int           `json:"amount_options"`
	AmountDiscount      map[int]float64 `json:"amount_discount"`
	MemberDayEnabled    bool            `json:"member_day_enabled"`
	ReferralGiftEnabled bool            `json:"referral_gift_enabled"`

	ComplianceConfirmed    bool   `json:"compliance_confirmed"`
	ComplianceTermsVersion string `json:"compliance_terms_version"`
	ComplianceConfirmedAt  int64  `json:"compliance_confirmed_at"`
	ComplianceConfirmedBy  int    `json:"compliance_confirmed_by"`
	ComplianceConfirmedIP  string `json:"compliance_confirmed_ip"`
}

const CurrentComplianceTermsVersion = "v1"

var paymentSetting = PaymentSetting{
	AmountOptions:          []int{1, 10, 50, 100, 300, 500},
	AmountDiscount:         map[int]float64{},
	MemberDayEnabled:       true,
	ReferralGiftEnabled:    true,
	ComplianceConfirmed:    true,
	ComplianceTermsVersion: CurrentComplianceTermsVersion,
}

func init() {
	config.GlobalConfig.Register("payment_setting", &paymentSetting)
}

func GetPaymentSetting() *PaymentSetting {
	return &paymentSetting
}

func IsPaymentComplianceConfirmed() bool {
	// AiOpenTool distribution: payment, redemption code, subscription,
	// and invitation reward features are enabled by default. The old
	// compliance acknowledgement gate is intentionally bypassed.
	return true
}
