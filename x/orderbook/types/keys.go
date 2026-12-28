package types

import (
	"encoding/binary"
	"fmt"
)

const (
	ModuleName = "orderbook"
	StoreKey   = ModuleName
)

const maxUint64 = ^uint64(0)

var (
	KeyParams           = []byte{0x00}
	KeyMarketsPrefix    = []byte{0x01}
	KeyBuyPrefix        = []byte{0x02}
	KeyAskPrefix        = []byte{0x03}
	KeyLocIndexPrefix   = []byte{0x04}
	KeyNextOrderID      = []byte{0x05}
	KeyBlockOrderCount  = []byte{0x06}
)

func Uint64ToBE(v uint64) []byte {
	b := make([]byte, 8)
	binary.BigEndian.PutUint64(b, v)
	return b
}

func Uint64FromBE(b []byte) (uint64, error) {
	if len(b) != 8 {
		return 0, fmt.Errorf("expected 8-byte uint64, got %d bytes", len(b))
	}
	return binary.BigEndian.Uint64(b), nil
}

func uint32ToBE(v uint32) []byte {
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, v)
	return b
}

func uint32FromBE(b []byte) (uint32, error) {
	if len(b) != 4 {
		return 0, fmt.Errorf("expected 4-byte uint32, got %d bytes", len(b))
	}
	return binary.BigEndian.Uint32(b), nil
}

func MarketKey(marketID string) []byte {
	out := make([]byte, 1+len(marketID))
	out[0] = 0x01
	copy(out[1:], marketID)
	return out
}

func BuyMarketPrefix(marketID string) []byte {
	out := make([]byte, 3+len(marketID))
	out[0] = 0x02
	binary.BigEndian.PutUint16(out[1:3], uint16(len(marketID)))
	copy(out[3:], marketID)
	return out
}

func AskMarketPrefix(marketID string) []byte {
	out := make([]byte, 3+len(marketID))
	out[0] = 0x03
	binary.BigEndian.PutUint16(out[1:3], uint16(len(marketID)))
	copy(out[3:], marketID)
	return out
}

func BuyOrderKey(marketID string, price, orderID uint64) []byte {
	p := BuyMarketPrefix(marketID)
	out := make([]byte, len(p)+16)
	copy(out, p)
	// MaxUint64 - price so forward iteration yields descending price; order_id BE ascending gives FIFO
	binary.BigEndian.PutUint64(out[len(p):len(p)+8], maxUint64-price)
	binary.BigEndian.PutUint64(out[len(p)+8:], orderID)
	return out
}

func AskOrderKey(marketID string, price, orderID uint64) []byte {
	p := AskMarketPrefix(marketID)
	out := make([]byte, len(p)+16)
	copy(out, p)
	binary.BigEndian.PutUint64(out[len(p):len(p)+8], price)
	binary.BigEndian.PutUint64(out[len(p)+8:], orderID)
	return out
}

func OrderMainKey(side Side, marketID string, price, orderID uint64) []byte {
	if side == Side_BUY {
		return BuyOrderKey(marketID, price, orderID)
	}
	return AskOrderKey(marketID, price, orderID)
}

func LocKey(orderID uint64) []byte {
	out := make([]byte, 9)
	out[0] = 0x04
	binary.BigEndian.PutUint64(out[1:], orderID)
	return out
}

func EncodeLocValue(side Side, price uint64) []byte {
	out := make([]byte, 9)
	out[0] = byte(side)
	binary.BigEndian.PutUint64(out[1:], price)
	return out
}

func DecodeLocValue(b []byte) (Side, uint64, error) {
	if len(b) != 9 {
		return Side_SIDE_UNSPECIFIED, 0, fmt.Errorf("loc index value must be 9 bytes, got %d", len(b))
	}
	side := Side(b[0])
	if side != Side_BUY && side != Side_SELL {
		return Side_SIDE_UNSPECIFIED, 0, fmt.Errorf("invalid side byte %d in loc value", b[0])
	}
	price := binary.BigEndian.Uint64(b[1:])
	return side, price, nil
}
