package executor

import (
	"errors"
	"strings"

	"github.com/axpace/axpace/internal/config"
)

// CustomDriver executes a user-defined YAML CLI runner from <home>/runners/<name>.yaml.
type CustomDriver struct {
	spec config.CustomRunner
}

// NewCustomDriver wraps a validated CustomRunner configuration as a CLIDriver.
func NewCustomDriver(spec config.CustomRunner) *CustomDriver {
	return &CustomDriver{spec: spec}
}

func (d *CustomDriver) Info() DriverInfo {
	desc := d.spec.Description
	if desc == "" {
		desc = "커스텀 YAML 러너 (" + d.spec.Bin + ")"
	}
	return DriverInfo{
		Name:        d.spec.Name,
		DefaultBin:  d.spec.Bin,
		Description: desc,
		Custom:      true,
		Caps: DriverCaps{
			Sessions:          len(d.spec.ResumeArgs) > 0 || d.spec.SessionField != "",
			HasNativeRestrict: d.spec.HasNativeRestrict,
		},
	}
}

func (d *CustomDriver) BuildInvocation(req InvokeRequest) (Invocation, error) {
	vars := templateVars(req)
	base := d.spec.Args
	if req.SessionID != "" && len(d.spec.ResumeArgs) > 0 {
		base = d.spec.ResumeArgs
	}
	args, usedPrompt := expandArgsTemplate(base, vars)

	if d.spec.ModelFlag != "" && req.Space.Model != "" {
		args = append(args, d.spec.ModelFlag, req.Space.Model)
	}
	if len(req.Space.Args) > 0 {
		extra, extraPrompt := expandArgsTemplate(req.Space.Args, vars)
		if extraPrompt {
			usedPrompt = true
		}
		args = append(args, extra...)
	}

	var stdin string
	if !usedPrompt {
		if d.spec.PromptVia == "arg" {
			args = append(args, req.Prompt)
		} else {
			stdin = req.Prompt
		}
	}

	var env map[string]string
	if !req.Remote && len(d.spec.Env) > 0 {
		env = make(map[string]string, len(d.spec.Env))
		for k, v := range d.spec.Env {
			if !strings.HasPrefix(k, "AXPACE_") {
				env[k] = v
			}
		}
	}
	return Invocation{Args: args, Stdin: stdin, Env: env}, nil
}

func (d *CustomDriver) ParseOutput(stdout, stderr string, _ []byte, runErr error, prevSession string) (InvokeResult, error) {
	format := d.spec.OutputFormat
	if format == "" {
		format = "text"
	}
	if format == "json" || format == "jsonl" {
		text, sid, isErr, errMsg, ok := parseFlexibleJSON(stdout, d.spec.ResultField, d.spec.SessionField)
		if sid == "" {
			sid = prevSession
		}
		if ok {
			if isErr {
				msg := errMsg
				if msg == "" {
					msg = text
				}
				if msg == "" {
					msg = strings.TrimSpace(stderr)
				}
				if msg == "" {
					msg = d.spec.Name + " 실행 오류"
				}
				return InvokeResult{SessionID: sid}, errors.New(msg)
			}
			if runErr == nil && text != "" {
				return InvokeResult{Text: text, SessionID: sid}, nil
			}
		}
		if runErr != nil {
			return InvokeResult{SessionID: sid}, cliError(d.spec.Name, runErr, stdout, stderr)
		}
		if text != "" {
			return InvokeResult{Text: text, SessionID: sid}, nil
		}
		return InvokeResult{Text: strings.TrimSpace(stdout), SessionID: sid}, nil
	}
	if runErr != nil {
		return InvokeResult{SessionID: prevSession}, cliError(d.spec.Name, runErr, stdout, stderr)
	}
	return InvokeResult{Text: strings.TrimSpace(stdout), SessionID: prevSession}, nil
}
