package core

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"time"
)

var providerDialRotation atomic.Uint64

const providerDialAttemptTimeout = 6 * time.Second

// dialProviderPreferIPv4 供黄果剧场直连的 tls-client 使用。
// 当前网络到 Cloudflare 的 IPv6 偶发 read reset、IPv4 多地址中也有慢节点：
// 优先试 IPv4，并在每次重新拨号时轮换起点，避免连续重试都落在同一个坏地址上。
func dialProviderPreferIPv4(ctx context.Context, network, addr string) (net.Conn, error) {
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return (&net.Dialer{Timeout: providerDialAttemptTimeout}).DialContext(ctx, network, addr)
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if ip := net.ParseIP(host); ip != nil {
		return (&net.Dialer{Timeout: providerDialAttemptTimeout}).DialContext(ctx, network, addr)
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	ips, lookupErr := net.DefaultResolver.LookupIPAddr(lookupCtx, host)
	cancel()
	if lookupErr != nil || len(ips) == 0 {
		return (&net.Dialer{Timeout: providerDialAttemptTimeout}).DialContext(ctx, network, addr)
	}
	ordered := preferIPv4Addresses(ips)
	v4Count := 0
	for _, ip := range ordered {
		if ip.IP.To4() != nil {
			v4Count++
		}
	}
	// 有 IPv4 时只在 IPv4 地址之间轮换起点，全部失败后再退回 IPv6。
	start := 0
	if v4Count > 0 {
		start = int((providerDialRotation.Add(1) - 1) % uint64(v4Count))
	} else {
		start = int((providerDialRotation.Add(1) - 1) % uint64(len(ordered)))
	}
	var firstErr error
	for i := 0; i < len(ordered); i++ {
		if ctx.Err() != nil {
			break
		}
		target := ordered[(start+i)%len(ordered)]
		dialer := &net.Dialer{Timeout: providerDialAttemptTimeout, KeepAlive: 30 * time.Second}
		conn, dialErr := dialer.DialContext(ctx, "tcp", net.JoinHostPort(target.String(), port))
		if dialErr == nil {
			return conn, nil
		}
		if firstErr == nil {
			firstErr = dialErr
		}
	}
	if firstErr == nil {
		firstErr = ctx.Err()
	}
	if firstErr == nil {
		firstErr = errors.New("站源域名未解析到可连接地址")
	}
	return nil, firstErr
}

func preferIPv4Addresses(ips []net.IPAddr) []net.IPAddr {
	v4 := make([]net.IPAddr, 0, len(ips))
	v6 := make([]net.IPAddr, 0, len(ips))
	for _, ip := range ips {
		if ip.IP.To4() != nil {
			v4 = append(v4, ip)
		} else {
			v6 = append(v6, ip)
		}
	}
	return append(v4, v6...)
}
