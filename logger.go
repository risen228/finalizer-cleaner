package main

import (
	"fmt"
	"log"
	"os"
)

// Logger provides structured logging capabilities
type Logger struct {
	info    *log.Logger
	warn    *log.Logger
	error   *log.Logger
	verbose bool
}

// NewLogger creates a new logger instance
func NewLogger() *Logger {
	return &Logger{
		info:    log.New(os.Stdout, "INFO: ", log.Ldate|log.Ltime|log.Lshortfile),
		warn:    log.New(os.Stdout, "WARN: ", log.Ldate|log.Ltime|log.Lshortfile),
		error:   log.New(os.Stderr, "ERROR: ", log.Ldate|log.Ltime|log.Lshortfile),
		verbose: false,
	}
}

// NewVerboseLogger creates a new logger instance with verbosity setting
func NewVerboseLogger(verbose bool) *Logger {
	return &Logger{
		info:    log.New(os.Stdout, "INFO: ", log.Ldate|log.Ltime|log.Lshortfile),
		warn:    log.New(os.Stdout, "WARN: ", log.Ldate|log.Ltime|log.Lshortfile),
		error:   log.New(os.Stderr, "ERROR: ", log.Ldate|log.Ltime|log.Lshortfile),
		verbose: verbose,
	}
}

// Info logs an informational message (only in verbose mode)
func (l *Logger) Info(format string, v ...interface{}) {
	if l.verbose {
		l.info.Printf(format, v...)
	}
}

// Warn logs a warning message
func (l *Logger) Warn(format string, v ...interface{}) {
	l.warn.Printf(format, v...)
}

// Error logs an error message
func (l *Logger) Error(format string, v ...interface{}) {
	l.error.Printf(format, v...)
}

// Fatal logs an error message and exits
func (l *Logger) Fatal(err error) {
	l.error.Println(err)
	os.Exit(1)
}

// Printf provides fmt.Printf compatibility
func (l *Logger) Printf(format string, v ...interface{}) {
	fmt.Printf(format, v...)
}
