//go:build tamago

package baremetal

import (
	"fmt"
	"log/slog"
	"net"

	"github.com/usbarmory/tamago/board/qemu/microvm"
	"github.com/usbarmory/tamago/kvm/virtio"

	gnet "github.com/usbarmory/go-net"
	vnet "github.com/usbarmory/go-net/virtio"
)

// irqVector is the processor vector the I/O APIC routes the virtio-net
// interrupt to.
const irqVector = 32

// startNetwork brings up the microvm board's first virtio-net device with a
// gVisor TCP/IP stack, plus a loopback interface, and points package net at
// it. addr is CIDR notation.
//
// Listen on all interfaces with an empty host (":7777", Barn's default): go-net
// passes "0.0.0.0" to gVisor as a local address, which gVisor rejects with
// "bad local address".
func startNetwork(addr, gateway string) (mac string, err error) {
	dev := &vnet.Net{
		Transport:    &virtio.MMIO{Base: microvm.VIRTIO_NET0_BASE},
		IRQ:          microvm.VIRTIO_NET0_IRQ,
		HeaderLength: 10,
		MTU:          gnet.MTU,
	}
	if err := dev.Init(); err != nil {
		return "", fmt.Errorf("initialize virtio-net: %w", err)
	}
	config := dev.Config()
	mac = net.HardwareAddr(config.MAC[:]).String()
	stack := gnet.NewGVisorStack(gnet.NICID)
	iface := &gnet.Interface{NetworkDevice: dev, Stack: stack}
	if err := iface.Init(addr, mac, gateway); err != nil {
		return "", fmt.Errorf("initialize TCP/IP stack: %w", err)
	}
	// Barn's debug and operator endpoints listen on 127.0.0.1.
	if err := stack.EnableLoopback(); err != nil {
		return "", fmt.Errorf("enable loopback: %w", err)
	}
	iface.HandleStackErr = func(err error, tx bool) {
		slog.Warn("network stack error", slog.Bool("transmit", tx), slog.String("err", err.Error()))
	}
	if err := iface.Stack.EnableICMP(); err != nil {
		return "", fmt.Errorf("enable ICMP: %w", err)
	}
	net.SocketFunc = iface.Stack.Socket
	dev.Start()
	go serviceNetworkInterrupts(dev, iface)
	return mac, nil
}

// serviceNetworkInterrupts moves every received frame into the stack when the
// device interrupts. The I/O APIC pin is edge triggered and QEMU signals each
// event, so the device interrupt needs no acknowledgement here.
func serviceNetworkInterrupts(dev *vnet.Net, iface *gnet.Interface) {
	cpu := microvm.AMD64
	if cpu.LAPIC != nil {
		cpu.LAPIC.Enable()
	}
	microvm.IOAPIC1.EnableInterrupt(dev.IRQ, irqVector)
	buf := make([]byte, dev.HeaderLength+gnet.EthernetMaximumSize+gnet.MTU)
	cpu.ServiceInterrupts(func(irq int) {
		if irq != irqVector {
			slog.Warn("unexpected interrupt", slog.Int("vector", irq))
			return
		}
		for {
			n, err := dev.ReceiveWithHeader(buf)
			if err != nil || n == 0 {
				return
			}
			iface.Stack.RecvInboundPacket(buf[dev.HeaderLength:n])
		}
	})
}
