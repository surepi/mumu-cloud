package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"time"

	"github.com/jackc/pgx/v5"
)

type wakeTarget struct {
	Address string `json:"address"`
	MAC     string `json:"mac"`
}

func (s *Server) ConfigureWake(raw string) error {
	if raw == "" {
		return nil
	}
	var targets map[string]wakeTarget
	if err := json.Unmarshal([]byte(raw), &targets); err != nil {
		return fmt.Errorf("MUMU_WAKE_TARGETS 应为主机 ID 到唤醒目标的 JSON 对象")
	}
	for id, target := range targets {
		mac, err := net.ParseMAC(target.MAC)
		addr, parse := netip.ParseAddrPort(target.Address)
		if !runIDPattern.MatchString(id) || err != nil || len(mac) != 6 || parse != nil || !addr.Addr().Is4() ||
			addr.Addr().IsMulticast() || addr.Addr().IsUnspecified() || addr.Port() == 0 {
			return fmt.Errorf("主机 %q 的 Wake-on-LAN 目标无效", id)
		}
	}
	s.wakeTargets = targets
	return nil
}

func wakePacket(mac net.HardwareAddr) []byte {
	body := make([]byte, 6+16*len(mac))
	for offset := 0; offset < 6; offset++ {
		body[offset] = 0xff
	}
	for offset := 6; offset < len(body); offset += len(mac) {
		copy(body[offset:], mac)
	}
	return body
}

func (s *Server) wakeHost(w http.ResponseWriter, r *http.Request) error {
	host := r.PathValue("host")
	target, ok := s.wakeTargets[host]
	if !ok {
		return fail(404, "尚未配置主机唤醒目标")
	}
	ctx := r.Context()
	err := s.adminWrite(r, func(tx pgx.Tx, admin user) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM hosts WHERE id=$1)`, host).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return fail(404, "主机不存在")
		}
		return audit(ctx, tx, admin, "host.wake.requested", host)
	}, nil)
	if err != nil {
		return err
	}
	send, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(send, "udp4", target.Address)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
	mac, _ := net.ParseMAC(target.MAC)
	if _, err := conn.Write(wakePacket(mac)); err != nil {
		return err
	}
	w.WriteHeader(204)
	return nil
}
