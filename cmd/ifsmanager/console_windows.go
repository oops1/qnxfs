package main

import (
	"os"
	"syscall"
	"unsafe"
)

var (
	kernel32         = syscall.NewLazyDLL("kernel32.dll")
	user32           = syscall.NewLazyDLL("user32.dll")
	procAttach       = kernel32.NewProc("AttachConsole")
	procGetStdHandle = kernel32.NewProc("GetStdHandle")
	procMessageBox   = user32.NewProc("MessageBoxW")
)

const (
	attachParent   = ^uintptr(0)  // ATTACH_PARENT_PROCESS
	stdErrorHandle = ^uintptr(11) // STD_ERROR_HANDLE (-12)
)

// setupConsole находит, куда писать вывод.
//
// Консольная сборка и перенаправленный вывод уже имеют stderr.
// GUI-сборка из терминала подключается к консоли родителя.
func setupConsole() bool {
	if h, _, _ := procGetStdHandle.Call(stdErrorHandle); h != 0 && h != ^uintptr(0) {
		return true
	}
	if r, _, _ := procAttach.Call(attachParent); r == 0 {
		return false
	}
	name, _ := syscall.UTF16PtrFromString("CONOUT$")
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		return false
	}
	// NewFile видит консоль и пишет через WriteConsoleW
	f := os.NewFile(uintptr(h), "CONOUT$")
	os.Stdout, os.Stderr = f, f
	return true
}

// fatalBox показывает ошибку запуска окном Windows.
func fatalBox(title, msg string) {
	t, _ := syscall.UTF16PtrFromString(title)
	m, _ := syscall.UTF16PtrFromString(msg)
	const mbIconError = 0x10
	procMessageBox.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), mbIconError)
}
