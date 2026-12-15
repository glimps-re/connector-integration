package sdk

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strings"

	"github.com/glimps-re/connector-integration/sdk/events"
	"github.com/glimps-re/connector-integration/sdk/validation"
	"github.com/go-playground/locales/en"
	ut "github.com/go-playground/universal-translator"
	"github.com/go-playground/validator/v10"
	en_translations "github.com/go-playground/validator/v10/translations/en"
	"github.com/labstack/echo/v4"
)

var validConnectorTypes = []string{DummyKey, M365Key, ICAPKey, SharepointKey, HostKey, LeviaKey, GESKey, GMalwareKey}

// ConnectorKindTag is the validator tag validating a ConnectorKind.
const ConnectorKindTag = "connector_kind"

// ConnectorTypeTag is the validator tag validating a connector type.
const ConnectorTypeTag = "connector_type"

// CustomValidations returns every enum validation exposed by the SDK, keyed by
// its validator tag. Consumers can register them on their own validator with
// validation.Register instead of relying on DefaultValidator.
func CustomValidations() map[string]validation.EnumValidation {
	return map[string]validation.EnumValidation{
		ConnectorTypeTag:                  validation.NewEnumValidation(validConnectorTypes),
		events.MitigationActionTag:        events.MitigationAction("").Validation(),
		events.MitigationReasonTag:        events.MitigationReason("").Validation(),
		events.MitigationInfoTypeTag:      events.MitigationInfoType("").Validation(),
		events.EventTypeTag:               events.EventType("").Validation(),
		TaskActionTag:                     ActionType("").Validation(),
		TaskStatusTag:                     TaskStatus("").Validation(),
		ConnectorKindTag:                  validation.NewEnumValidation(ConnectorKind("").Values()),
		DecisionTag:                       Decision("").Validation(),
		events.QualificationTriggerTag:    events.QualificationTrigger("").Validation(),
		events.QualificationCategoryTag:   events.QualificationCategory("").Validation(),
		events.QualificationConfidenceTag: events.QualificationConfidence("").Validation(),
		events.VerdictTag:                 events.Verdict("").Validation(),
		events.QualificationStatusTag:     events.QualificationStatus("").Validation(),
		events.ProposedActionStatusTag:    events.ProposedActionStatus("").Validation(),
		events.ProposedActionTypeTag:      events.ProposedActionType("").Validation(),
		events.ChatStatusTag:              events.ChatStatus("").Validation(),
		events.ChatActionTypeTag:          events.ChatActionType("").Validation(),
	}
}

// StrictJSONSerializer implements JSON encoding using encoding/json with DisallowUnknownFields
type StrictJSONSerializer struct{}

// Serialize converts an interface into a json and writes it to the response.
// You can optionally use the indent parameter to produce pretty JSONs.
func (d StrictJSONSerializer) Serialize(c echo.Context, i any, indent string) error {
	enc := json.NewEncoder(c.Response())
	if indent != "" {
		enc.SetIndent("", indent)
	}
	return enc.Encode(i)
}

// Deserialize reads a JSON from a request body and converts it into an interface.
func (d StrictJSONSerializer) Deserialize(c echo.Context, i any) (err error) {
	dec := json.NewDecoder(c.Request().Body)
	dec.DisallowUnknownFields()
	err = dec.Decode(i)
	if err != nil {
		return newValidationError(err)
	}
	return
}

// Return a default echo.Validator with basic validation and translation
func DefaultValidator() (v *defaultValidator, err error) {
	en := en.New()
	uni := ut.New(en, en)
	trans, _ := uni.GetTranslator("en")
	validate := validator.New()
	validate.RegisterTagNameFunc(func(fld reflect.StructField) string {
		name, _, _ := strings.Cut(fld.Tag.Get("json"), ",")
		if name == "-" {
			return ""
		}
		return name
	})
	err = validation.Register(validate, trans, CustomValidations())
	if err != nil {
		return
	}
	err = en_translations.RegisterDefaultTranslations(validate, trans)
	if err != nil {
		return
	}
	v = &defaultValidator{Validator: validate, Trans: trans}
	return
}

type defaultValidator struct {
	Trans     ut.Translator
	Validator *validator.Validate
}

func (v *defaultValidator) Validate(i any) error {
	if err := v.Validator.Struct(i); err != nil {
		return err
	}
	return nil
}

func BindAndValidate(c echo.Context, model any) (err error) {
	// Bind check params in given order: route, request (get and delete only), body
	if err = c.Bind(model); err != nil {
		return newValidationError(err)
	}

	if err = c.Validate(model); err != nil {
		return newValidationError(err)
	}
	return nil
}

func BindAndValidateConfig(connectorType string, payload json.RawMessage) (config any, err error) {
	config, err = InitDefault(connectorType)
	if err != nil {
		return
	}
	err = BindAndValidateRaw(config, payload)
	if err != nil {
		return
	}
	return
}

func BindRaw(model any, raw []byte) (err error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	err = dec.Decode(model)
	if err != nil {
		return newValidationError(err)
	}
	return
}

// Can be used to validate raw data. Useful to validate embed json.RawMessage for instance.
func BindAndValidateRaw(model any, raw []byte) (err error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	err = dec.Decode(model)
	if err != nil {
		return newValidationError(err)
	}
	return validateModel(model)
}

// ConfigChecker is implemented by the configs with rules the validator tags cannot express.
type ConfigChecker interface {
	CheckConfig() error
}

func validateModel(model any) (err error) {
	v, err := DefaultValidator()
	if err != nil {
		return newValidationError(err)
	}
	if err := v.Validate(model); err != nil {
		return newValidationError(err)
	}
	if c, ok := model.(ConfigChecker); ok {
		if err := c.CheckConfig(); err != nil {
			// shown as is by the console (a bare error would only read "cannot bind to model")
			return ValidationError{Details: []echo.Map{{"config": err.Error()}}}
		}
	}
	return
}

func newValidationError(err error) (newError ValidationError) {
	reg := regexp.MustCompile("json: unknown field \"(.*)\"")
	field := reg.FindStringSubmatch(err.Error())
	switch {
	case len(field) > 0:
		newError.Details = []echo.Map{{field[1]: "unknown field"}}
	default:
		newError.Err = err
	}
	return
}

// MUST BE used for validation error. Will be return as ResponseError with a http code 400 (bad request)
type ValidationError struct {
	Details []echo.Map `json:"details"`
	Err     error      `json:"error"`
}

func (e ValidationError) Error() string {
	if e.Err != nil {
		return e.Err.Error()
	}
	if e.Details != nil {
		return fmt.Sprint(e.Details)
	}
	return "ValidationError"
}

func (e ValidationError) Unwrap() error {
	return e.Err
}
