//go:build linux && (386 || amd64 || arm)

package transport

// tcflsh is the TCFLSH ioctl, which package syscall leaves out on these architectures (the kernel's asm-generic value).
const tcflsh = 0x540B
