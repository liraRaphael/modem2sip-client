package config

import (
	"fmt"
	"os"
	"reflect"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
	"go.bug.st/serial"
)

type (
	BaudRate int
	DataBits int
	Parity   serial.Parity
	StopBits serial.StopBits

	configData struct {
		ModemBaudRate BaudRate `env:"MODEM_BAUDRATE,115200"`
		ModemDataBits DataBits `env:"MODEM_DATABITS,8"`
		ModemParity   Parity   `env:"MODEM_PARITY,0"`
		ModemStopBits StopBits `env:"MODEM_STOPBITS,0"`

		ModemPortName string `env:"MODEM_PORTNAME"`

		ModemEventsBufferSize int `env:"MODEM_EVENTS_BUFFER_SIZE,4096"`
	}
)

var (
	config    *configData
	configErr error
)

func GetConfig() *configData {
	return config
}

func GetConfigError() error {
	return configErr
}

func init() {
	configErr = loadConfigEnv()
}

func loadConfigEnv() error {
	if config == nil {
		config = &configData{}
	}

	_ = godotenv.Load()

	err := getStructsValuesByTag(config, "env", getConfigEnv)
	if err != nil {
		return err
	}

	return nil
}

func getConfigEnv(field reflect.Value, values []string) (string, error) {
	if len(values) == 0 {
		return "", fmt.Errorf("no environment variable specified")
	}

	tagName := values[0]

	envValue, exists := os.LookupEnv(tagName)
	if !exists && len(values) > 1 {
		envValue = values[1] // Use default value if provided
	}

	if envValue == "" {
		return "", fmt.Errorf("environment variable %s is not set and no default value provided", tagName)
	}

	return envValue, nil
}

func getStructsValuesByTag(data any, tagNameField string, f func(field reflect.Value, values []string) (string, error)) error {
	value := reflect.ValueOf(data).Elem()
	typeOfConfig := value.Type()

	for i := 0; i < value.NumField(); i++ {
		fieldValue := value.Field(i)
		fieldType := typeOfConfig.Field(i)
		tag := fieldType.Tag.Get(tagNameField)
		if tag == "" {
			continue
		}

		values := strings.Split(tag, ",")

		val, err := f(fieldValue, values)
		if err != nil {
			return err
		}

		err = setFieldValue(fieldValue, val, tag)
		if err != nil {
			return err
		}
	}
	return nil
}

func setFieldValue(fieldValue reflect.Value, envValue string, envName string) error {
	fieldType := fieldValue.Type()
	fieldValue.Set(reflect.Zero(fieldType))

	switch fieldValue.Kind() {
	case reflect.String:
		fieldValue.SetString(envValue)
	case reflect.Int:
		parsed, err := strconv.Atoi(envValue)
		if err != nil {
			return fmt.Errorf("invalid value for %s: %q", envName, envValue)
		}
		fieldValue.SetInt(int64(parsed))
	case reflect.Bool:
		parsed, err := strconv.ParseBool(envValue)
		if err != nil {
			return fmt.Errorf("invalid value for %s: %q", envName, envValue)
		}
		fieldValue.SetBool(parsed)
	case reflect.Float64:
		parsed, err := strconv.ParseFloat(envValue, 64)
		if err != nil {
			return fmt.Errorf("invalid value for %s: %q", envName, envValue)
		}
		fieldValue.SetFloat(parsed)
	case reflect.Uint:
		parsed, err := strconv.ParseUint(envValue, 10, 64)
		if err != nil {
			return fmt.Errorf("invalid value for %s: %q", envName, envValue)
		}
		fieldValue.SetUint(parsed)
	default:
		return fmt.Errorf("unsupported config field type: %s", fieldValue.Type())
	}
	return nil
}
