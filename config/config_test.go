/*
File: config_test.go
Description: Tests for loading configuration values from the environment.
Authors: liraRaphael and Claude (AI)
*/

package config

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

// unsetEnv removes an environment variable and restores it when the test ends.
func unsetEnv(t *testing.T, name string) {
	t.Helper()

	value, exists := os.LookupEnv(name)
	if err := os.Unsetenv(name); err != nil {
		t.Fatalf("unset %s: %v", name, err)
	}
	t.Cleanup(func() {
		if exists {
			_ = os.Setenv(name, value)
		} else {
			_ = os.Unsetenv(name)
		}
	})
}

// TestGetConfigEnv verifies how values, defaults and missing variables are resolved.
func TestGetConfigEnv(t *testing.T) {
	unsetEnv(t, "TEST_CONFIG_VALUE")

	field := reflect.Value{}
	got, err := getConfigEnv(field, nil)
	if err == nil || !strings.Contains(err.Error(), "no environment variable specified") {
		t.Fatalf("getConfigEnv(no values) = %q, %v", got, err)
	}

	got, err = getConfigEnv(field, []string{"TEST_CONFIG_VALUE"})
	if err == nil || !strings.Contains(err.Error(), "TEST_CONFIG_VALUE") {
		t.Fatalf("getConfigEnv(missing) = %q, %v", got, err)
	}

	got, err = getConfigEnv(field, []string{"TEST_CONFIG_VALUE", "fallback"})
	if err != nil || got != "fallback" {
		t.Fatalf("getConfigEnv(default) = %q, %v", got, err)
	}

	t.Setenv("TEST_CONFIG_VALUE", "from-env")
	got, err = getConfigEnv(field, []string{"TEST_CONFIG_VALUE", "fallback"})
	if err != nil || got != "from-env" {
		t.Fatalf("getConfigEnv(environment) = %q, %v", got, err)
	}

	t.Setenv("TEST_CONFIG_VALUE", "")
	got, err = getConfigEnv(field, []string{"TEST_CONFIG_VALUE", "fallback"})
	if err == nil || !strings.Contains(err.Error(), "no default value provided") {
		t.Fatalf("getConfigEnv(empty) = %q, %v", got, err)
	}
}

// TestSetFieldValue verifies the conversion to each field type and its errors.
func TestSetFieldValue(t *testing.T) {
	tests := []struct {
		name      string
		kind      reflect.Kind
		raw       string
		want      any
		wantError string
	}{
		{name: "string", kind: reflect.String, raw: "COM1", want: "COM1"},
		{name: "int", kind: reflect.Int, raw: "115200", want: int64(115200)},
		{name: "bool", kind: reflect.Bool, raw: "true", want: true},
		{name: "float", kind: reflect.Float64, raw: "1.25", want: float64(1.25)},
		{name: "uint", kind: reflect.Uint, raw: "4096", want: uint64(4096)},
		{name: "invalid int", kind: reflect.Int, raw: "fast", wantError: "invalid value"},
		{name: "invalid bool", kind: reflect.Bool, raw: "maybe", wantError: "invalid value"},
		{name: "invalid float", kind: reflect.Float64, raw: "many", wantError: "invalid value"},
		{name: "invalid uint", kind: reflect.Uint, raw: "-1", wantError: "invalid value"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var field reflect.Value
			switch test.kind {
			case reflect.String:
				value := ""
				field = reflect.ValueOf(&value).Elem()
			case reflect.Int:
				value := int(0)
				field = reflect.ValueOf(&value).Elem()
			case reflect.Bool:
				value := false
				field = reflect.ValueOf(&value).Elem()
			case reflect.Float64:
				value := float64(0)
				field = reflect.ValueOf(&value).Elem()
			case reflect.Uint:
				value := uint(0)
				field = reflect.ValueOf(&value).Elem()
			}

			err := setFieldValue(field, test.raw, "TEST_FIELD")
			if test.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantError) {
					t.Fatalf("setFieldValue() error = %v, want containing %q", err, test.wantError)
				}
				return
			}
			if err != nil {
				t.Fatalf("setFieldValue() error = %v", err)
			}

			var got any
			switch test.kind {
			case reflect.String:
				got = field.String()
			case reflect.Int:
				got = field.Int()
			case reflect.Bool:
				got = field.Bool()
			case reflect.Float64:
				got = field.Float()
			case reflect.Uint:
				got = field.Uint()
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Errorf("setFieldValue() = %#v, want %#v", got, test.want)
			}
		})
	}

	value := struct{}{}
	field := reflect.ValueOf(&value).Elem()
	err := setFieldValue(field, "ignored", "TEST_FIELD")
	if err == nil || !strings.Contains(err.Error(), "unsupported config field type") {
		t.Fatalf("setFieldValue(unsupported) error = %v", err)
	}
}

// TestGetStructsValuesByTag verifies that only tagged fields are filled, from defaults or environment.
func TestGetStructsValuesByTag(t *testing.T) {
	type sample struct {
		Name    string `env:"TEST_SAMPLE_NAME,fallback"`
		Port    int    `env:"TEST_SAMPLE_PORT,9600"`
		Ignored string
	}

	unsetEnv(t, "TEST_SAMPLE_NAME")
	unsetEnv(t, "TEST_SAMPLE_PORT")

	value := sample{Ignored: "keep"}
	err := getStructsValuesByTag(&value, "env", getConfigEnv)
	if err != nil {
		t.Fatalf("getStructsValuesByTag() error = %v", err)
	}
	if value.Name != "fallback" || value.Port != 9600 {
		t.Errorf("getStructsValuesByTag() = %+v", value)
	}
	if value.Ignored != "keep" {
		t.Errorf("tagless field changed to %q", value.Ignored)
	}

	t.Setenv("TEST_SAMPLE_NAME", "custom")
	t.Setenv("TEST_SAMPLE_PORT", "57600")
	err = getStructsValuesByTag(&value, "env", getConfigEnv)
	if err != nil {
		t.Fatalf("getStructsValuesByTag(custom) error = %v", err)
	}
	if value.Name != "custom" || value.Port != 57600 {
		t.Errorf("getStructsValuesByTag(custom) = %+v", value)
	}

	t.Setenv("TEST_SAMPLE_PORT", "not-a-number")
	err = getStructsValuesByTag(&value, "env", getConfigEnv)
	if err == nil || !strings.Contains(err.Error(), "invalid value for TEST_SAMPLE_PORT") {
		t.Fatalf("getStructsValuesByTag(invalid) error = %v", err)
	}
}

// TestLoadConfigEnv verifies the loading of custom and default modem settings.
func TestLoadConfigEnv(t *testing.T) {
	names := []string{
		"MODEM_BAUDRATE",
		"MODEM_DATABITS",
		"MODEM_PARITY",
		"MODEM_STOPBITS",
		"MODEM_PORTNAME",
		"MODEM_EVENTS_BUFFER_SIZE",
	}
	for _, name := range names {
		unsetEnv(t, name)
	}

	previousConfig := config
	t.Cleanup(func() { config = previousConfig })

	config = nil
	t.Setenv("MODEM_PORTNAME", "COM1")
	t.Setenv("MODEM_BAUDRATE", "57600")
	t.Setenv("MODEM_DATABITS", "7")
	t.Setenv("MODEM_PARITY", "1")
	t.Setenv("MODEM_STOPBITS", "2")
	t.Setenv("MODEM_EVENTS_BUFFER_SIZE", "8192")

	if err := loadConfigEnv(); err != nil {
		t.Fatalf("loadConfigEnv() error = %v", err)
	}

	got := GetConfig()
	if got == nil {
		t.Fatal("GetConfig() = nil")
	}
	if got.ModemPortName != "COM1" ||
		got.ModemBaudRate != 57600 ||
		got.ModemDataBits != 7 ||
		got.ModemParity != 1 ||
		got.ModemStopBits != 2 ||
		got.ModemEventsBufferSize != 8192 {
		t.Errorf("GetConfig() = %+v", got)
	}

	config = nil
	for _, name := range names {
		unsetEnv(t, name)
	}
	t.Setenv("MODEM_PORTNAME", "COM2")
	if err := loadConfigEnv(); err != nil {
		t.Fatalf("loadConfigEnv(defaults) error = %v", err)
	}
	got = GetConfig()
	if got.ModemBaudRate != 115200 ||
		got.ModemDataBits != 8 ||
		got.ModemParity != 0 ||
		got.ModemStopBits != 0 ||
		got.ModemEventsBufferSize != 4096 {
		t.Errorf("defaults = %+v", got)
	}
}

// TestGetConfigError verifies that the stored loading error is returned.
func TestGetConfigError(t *testing.T) {
	previousConfigErr := configErr
	t.Cleanup(func() { configErr = previousConfigErr })

	configErr = nil
	if err := GetConfigError(); err != nil {
		t.Errorf("GetConfigError() = %v, want nil", err)
	}

	configErr = os.ErrNotExist
	if err := GetConfigError(); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("GetConfigError() = %v, want os.ErrNotExist", err)
	}
}

// TestDurationsOptionalAndCommaDefaults verifies duration parsing, optional values and defaults with commas.
func TestDurationsOptionalAndCommaDefaults(t *testing.T) {
	type sample struct {
		Wait     time.Duration `env:"TEST_SAMPLE_WAIT,1500ms"`
		List     string        `env:"TEST_SAMPLE_LIST,a,b"`
		Optional string        `env:"TEST_SAMPLE_OPTIONAL,"`
	}
	for _, name := range []string{"TEST_SAMPLE_WAIT", "TEST_SAMPLE_LIST", "TEST_SAMPLE_OPTIONAL"} {
		unsetEnv(t, name)
	}

	var value sample
	if err := getStructsValuesByTag(&value, "env", getConfigEnv); err != nil {
		t.Fatalf("getStructsValuesByTag() error = %v", err)
	}
	if value != (sample{Wait: 1500 * time.Millisecond, List: "a,b"}) {
		t.Errorf("getStructsValuesByTag() = %+v", value)
	}

	t.Setenv("TEST_SAMPLE_WAIT", "10")
	err := getStructsValuesByTag(&value, "env", getConfigEnv)
	if err == nil || !strings.Contains(err.Error(), "invalid value for TEST_SAMPLE_WAIT") {
		t.Fatalf("duration without unit: error = %v", err)
	}
}
