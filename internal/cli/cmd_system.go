package cli

import (
	"context"
	"net/url"
	"strings"
)

func (a *App) runStatus(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	fp := newFlagParser()
	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 0, "modora status"); err != nil {
		return err
	}
	res, err := b.Status(ctx)
	if err != nil {
		return err
	}
	if err := a.writeJSON(opts, res); err != nil {
		return err
	}
	if !res.OK {
		return &CLIError{
			Code:     "NOT_READY",
			Message:  "Modora backend is not ready",
			ExitCode: ExitError,
		}
	}
	return nil
}

func (a *App) runHealth(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	fp := newFlagParser()
	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 0, "modora health"); err != nil {
		return err
	}
	res, err := b.Status(ctx)
	if err != nil {
		return err
	}
	if err := a.writeJSON(opts, map[string]any{
		"mode":   res.Mode,
		"target": res.Target,
		"health": res.Health,
		"ready":  res.Ready,
		"ok":     res.OK,
	}); err != nil {
		return err
	}
	if !res.OK {
		return &CLIError{
			Code:     "NOT_READY",
			Message:  "Modora backend is not ready",
			ExitCode: ExitError,
		}
	}
	return nil
}

func (a *App) runMeta(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	fp := newFlagParser()
	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if err := rejectExtraArgs(pos, 0, "modora meta"); err != nil {
		return err
	}
	meta, err := b.Meta(ctx)
	if err != nil {
		return err
	}
	return a.writeJSON(opts, meta)
}

func (a *App) runAPI(ctx context.Context, b Backend, opts GlobalOptions, args []string) error {
	var dataStr, filePath string
	var fromStdin, includeMeta bool
	var headers, queries []string

	fp := newFlagParser()
	fp.String("data", "d", &dataStr, nil)
	fp.String("json", "", &dataStr, nil)
	fp.String("file", "f", &filePath, nil)
	fp.Bool("stdin", "", &fromStdin, nil)
	fp.StringSlice("header", "H", &headers)
	fp.StringSlice("query", "q", &queries)
	fp.Bool("include", "i", &includeMeta, nil)

	pos, err := fp.Parse(args)
	if err != nil {
		return err
	}
	if len(pos) == 0 || len(pos) > 2 {
		return usageError("usage: modora api [METHOD] <PATH> [--data JSON | --file PATH | --stdin] [-H 'Key: Value'] [-q k=v] [-i]")
	}

	method := "GET"
	reqPath := pos[0]
	if len(pos) == 2 {
		method = strings.ToUpper(pos[0])
		reqPath = pos[1]
	}

	if len(queries) > 0 {
		q := url.Values{}
		for _, raw := range queries {
			k, v, err := parseKeyValue(raw)
			if err != nil {
				return err
			}
			q.Add(k, v)
		}
		sep := "?"
		if strings.Contains(reqPath, "?") {
			sep = "&"
		}
		reqPath += sep + q.Encode()
	}

	hdrMap := map[string]string{}
	for _, raw := range headers {
		colon := strings.IndexByte(raw, ':')
		if colon <= 0 {
			return usageError("invalid header %q; expected 'Name: Value'", raw)
		}
		hdrMap[strings.TrimSpace(raw[:colon])] = strings.TrimSpace(raw[colon+1:])
	}

	body, _, err := readInputBytes(dataStr, filePath, fromStdin, a.Stdin)
	if err != nil {
		return err
	}

	resp, err := b.RawRequest(ctx, RawAPIRequest{
		Method:  method,
		Path:    reqPath,
		Headers: hdrMap,
		Body:    body,
	})
	if err != nil {
		return err
	}
	if includeMeta {
		return a.writeJSON(opts, resp)
	}
	if opts.Format == "raw" {
		if s, ok := resp.Body.(string); ok {
			return a.writeRaw([]byte(s))
		}
	}
	if resp.Body == nil {
		return a.writeJSON(opts, map[string]any{"ok": true, "status": resp.Status})
	}
	return a.writeJSON(opts, resp.Body)
}
