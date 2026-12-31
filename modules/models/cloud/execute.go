package relay

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	ent "clara/ent/cloud"
	"clara/internal/apperror"
	"clara/internal/logging"
	"clara/internal/selected/billing/cloud"
	"clara/internal/selected/observability/cloud"
	"clara/internal/selected/settings/cloud"
	"clara/pkg/appwire"
	"clara/pkg/core/prompt"
	"clara/pkg/model"
	corerelay "clara/pkg/model/relay"
)

type destination struct {
	limits                                runtimesettings.ChannelLimits
	timeouts                              model.OutputTimeouts
	maxBytes                              int
	candidate                             Candidate
	channelName, keyName                  string
	codexAccount, account, alias, session string
	publicPrompt                          string
	upstream                              corerelay.Upstream
	params                                map[string]json.RawMessage
}

func (d destination) binding() [32]byte {
	raw, _ := json.Marshal([]any{d.candidate, d.upstream.BaseURL, d.upstream.Protocol, d.upstream.APIKey, d.codexAccount, d.upstream.Headers, d.params})
	return sha256.Sum256(raw)
}

// Locate the candidate without decrypting every channel in the fallback list.
func (c Candidate) suggestionID() string {
	raw, _ := json.Marshal(c)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func (s *Service) destination(ctx context.Context, candidate Candidate, family string) (destination, error) {
	out := destination{candidate: candidate}
	snapshot, err := s.cachedChannel(ctx, candidate.ChannelID)
	if err != nil {
		return out, err
	}
	channel := snapshot.config
	out.limits = channel.Limits
	secrets, err := s.decryptChannelCredentials(candidate.ChannelID, snapshot.ciphertext)
	if err != nil {
		return out, err
	}
	out.channelName, out.keyName = channel.Name, KeyName(channel, candidate.KeyID)
	if !channel.Enabled || !slices.Contains(channel.Models, candidate.Model) {
		return out, ErrRoute
	}
	keys := enabledKeys(channel, candidate.KeyID)
	if len(keys) == 0 || (candidate.KeyID == "" && len(channel.Keys) > 0) {
		return out, ErrUpstreamUnavailable
	}
	key, headers := secrets.Keys[candidate.KeyID], upstreamHeaders(secrets)
	out.upstream = corerelay.Upstream{BaseURL: baseURL(channel.Endpoint), Protocol: channelProtocol(channel, candidate.Model, family), Model: candidate.Model, APIKey: key, Headers: headers}
	if channel.Kind == ChannelKindCodex {
		out.codexAccount = secrets.Codex[candidate.KeyID].AccountID
		if out.codexAccount == "" {
			return out, ErrUpstreamUnavailable
		}
		out.upstream.BaseURL = s.codexEndpoint()
	}
	out.params = secrets.Parameters
	return out, nil
}

func channelProtocol(channel Channel, name, family string) corerelay.Protocol {
	if selected := channel.ModelProtocols[name]; selected != "" {
		return corerelay.Protocol(selected)
	}
	if slices.Contains(channel.Protocols, family) {
		return corerelay.Protocol(family)
	}
	return corerelay.Protocol(channel.Protocols[0])
}

func (s *Service) preflight(ctx context.Context, order []routeTarget, path, family string, raw []byte, payload map[string]json.RawMessage, previous continuation) error {
	for _, target := range order {
		snapshot, err := s.cachedChannel(ctx, target.ChannelID)
		if err != nil {
			continue
		}
		channel := snapshot.config
		if !channel.Enabled || !slices.Contains(channel.Models, target.Model) || len(enabledKeys(channel, target.KeyID)) == 0 {
			continue
		}
		protocol := channelProtocol(channel, target.Model, family)
		if family != string(protocol) && previous.replayable {
			body := clonePayload(payload)
			if replay(body, previous) {
				raw, _ = json.Marshal(body)
			}
		}
		return corerelay.ValidateConversion(path, raw, protocol)
	}
	return nil
}

func upstreamCredentials(channel Channel, secrets credentials) (string, http.Header) {
	var credential string
	for _, key := range channel.Keys {
		if key.Enabled {
			credential = secrets.Keys[key.ID]
			break
		}
	}
	return credential, upstreamHeaders(secrets)
}

func upstreamHeaders(secrets credentials) http.Header {
	headers := make(http.Header, len(secrets.Headers))
	for key, value := range secrets.Headers {
		headers.Set(key, value)
	}
	return headers
}

func applyHeaders(request *http.Request, headers http.Header) {
	for key, values := range headers {
		if key == "Host" {
			request.Host = values[0]
			continue
		}
		request.Header[key] = slices.Clone(values)
	}
}

func writeError(w http.ResponseWriter, status int, code, message string) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	kind := "gateway_error"
	if code == "conversion_error" || code == "invalid_request" || code == "previous_response_not_found" || code == model.MissingReasoningCode {
		kind = "invalid_request_error"
	}
	return json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"type": kind, "code": code, "message": message}})
}

func newRequest(r *http.Request, raw []byte) *http.Request {
	r = r.Clone(r.Context())
	r.Body = io.NopCloser(bytes.NewReader(raw))
	r.ContentLength = int64(len(raw))
	return r
}

func (s *Service) execute(w http.ResponseWriter, r *http.Request, account string, internal bool, socket *continuationStore) {
	ctx := r.Context()
	desktop, _ := ctx.Value(desktopRequest{}).(bool)
	suggestion := model.SuggestionRequestFrom(ctx)
	predict := model.IsSuggestion(ctx)
	requestFailure, _ := ctx.Value(failureRequestKey{}).(*failureRequest)
	if requestFailure == nil {
		requestFailure = &failureRequest{}
	}
	titleRequest := internal && ctx.Value(conversationTitleRequest{}) != nil
	started := time.Now()
	startedAt := started.UnixMilli()
	retryStartedAt, priorFailedMs, finishRequest := beginModelRequest(ctx, startedAt)
	limits := s.Auth.Settings.Limits()
	raw, readErr := corerelay.ReadRequestBodyLimit(w, r, limits.ModelRequestBytes)
	limitMessage := fmt.Sprintf("The model request exceeds the configured limit of %d bytes", limits.ModelRequestBytes)
	var err error
	var payload map[string]json.RawMessage
	var alias string
	valid := readErr == nil && json.Unmarshal(raw, &payload) == nil && json.Unmarshal(payload["model"], &alias) == nil && modelID.MatchString(alias)
	family := "responses"
	if r.URL.Path == "/v1/chat/completions" {
		family = "completions"
	}
	skipDefaultInstructions := internal && family == "responses" && hasDeveloperPrefix(payload["input"])
	protocol := family
	if internal {
		protocol = "agent"
	}
	if socket != nil {
		protocol = "responses.websocket"
	}
	var value Model
	var effectivePrice *Price
	var price json.RawMessage
	if valid && desktop && s.ModelDemo {
		value = DemoModel()
		if alias != value.ID {
			err = ErrModel
		}
	} else if valid {
		value, err = s.model(ctx, account, alias, internal)
		if value.Price != nil {
			current := value.Price.effectiveAt(started)
			current.Currency = s.Config.BillingCurrency
			effectivePrice = &current
			price, _ = json.Marshal(current)
		}
	}
	socketOut, _ := w.(*socketWriter)
	warmup := socketOut != nil && socketOut.warm
	var order []routeTarget
	var sourceBinding string
	var prevID, invalidCode, invalidMessage string
	var previous continuation
	if valid && err == nil && len(value.Candidates) > 0 {
		order, err = s.targets(ctx, value)
		if predict && err == nil && len(order) > 0 {
			// The prediction can only use its source route. A failed draft
			// must never advance the active route for the next user turn.
			var sourceID string
			sourceID, sourceBinding, _ = strings.Cut(suggestion.Route, ".")
			i := slices.IndexFunc(order, func(target routeTarget) bool {
				return target.suggestionID() == sourceID
			})
			if i < 0 || sourceBinding == "" {
				order, err = nil, ErrModel
			} else {
				order = order[i : i+1]
			}
		}
		if prior := payload["previous_response_id"]; family == "responses" && len(prior) > 0 && string(prior) != "null" {
			if json.Unmarshal(prior, &prevID) != nil || prevID == "" {
				invalidCode, invalidMessage = "invalid_request", "Invalid previous_response_id"
			} else {
				key := chainKey{account, alias, prevID}
				var ok bool
				if socket != nil {
					previous, ok = socket.get(key)
				}
				if !ok {
					previous, ok = s.chains.get(key)
				}
				if !ok {
					invalidCode, invalidMessage = "previous_response_not_found", "Resumed context is unavailable. Send the complete context again."
				} else if previous.replayable {
					items, valid := inputItems(payload["input"])
					if !valid {
						invalidCode, invalidMessage = "invalid_request", "Invalid Responses input"
					} else if check := corerelay.ValidateContinuation(previous.items, items); check != nil {
						invalidCode, invalidMessage = "invalid_request", check.Error()
					}
				}
			}
		}
		if !warmup && invalidCode == "" {
			if check := s.preflight(ctx, order, r.URL.Path, family, raw, payload, previous); check != nil {
				invalidCode, invalidMessage = "conversion_error", check.Error()
			}
		}
	}
	recordAlias := alias
	if !valid {
		recordAlias = ""
	}
	accountName := ""
	if identity, lookupErr := s.DB.AccountProfile(ctx, account); lookupErr == nil {
		accountName = identity.Label()
	}
	omitBodies := ctx.Value(omitRequestBodies{}) != nil
	var input requestlog.Body
	switch {
	case omitBodies:
		input.State = requestlog.StateOmitted
	case socketOut != nil:
		input = jsonLogBody(socketOut.input, limits.ModelRequestBytes)
	case readErr != nil:
		input.State = requestlog.StateIncomplete
		var tooLarge *http.MaxBytesError
		if errors.As(readErr, &tooLarge) {
			input.State = requestlog.StateTooLarge
		}
	case valid && utf8.Valid(raw):
		input = requestlog.Body{State: requestlog.StateSaved, Format: requestlog.JSONFormat, Data: raw}
	default:
		input = jsonLogBody(raw, limits.ModelRequestBytes)
	}
	entry := requestlog.Entry{
		Account: account, AccountName: accountName, Alias: recordAlias, Protocol: protocol, InboundProtocol: family,
		Started: startedAt, RetryStartedAt: retryStartedAt, PriorFailedMs: priorFailedMs,
		PriceVersion: value.PriceVersion, Price: price,
	}
	if valid && err == nil {
		entry.BillingCurrency = s.Config.BillingCurrency
	}
	if effectivePrice != nil {
		entry.PriceName = effectivePrice.Name
	}
	var wallet *billing.Service
	var logID int64
	var bodyLimit int
	var logErr error
	if !warmup && invalidCode == "" && effectivePrice != nil && effectivePrice.positive() && err == nil && len(order) > 0 {
		wallet = &billing.Service{DB: s.DB, Currency: effectivePrice.Currency}
		logID, bodyLimit, logErr = s.logs.StartBilled(ctx, entry, input, !omitBodies, *wallet)
	} else {
		logID, bodyLimit, logErr = s.logs.StartObserved(ctx, entry, input, !omitBodies)
	}
	logger := s.Log.With("protocol", protocol, "model_alias", value.ID)
	if logID != 0 {
		logger = logger.With("request_log_id", logID)
	}
	if logErr != nil && !errors.Is(logErr, billing.ErrInsufficient) {
		logger.WarnContext(ctx, "model request log start failed", "error_type", fmt.Sprintf("%T", logErr))
	}
	var captured *requestlog.Capture
	var privateResponse bool
	privateResponseTools, _ := ctx.Value(privateResponseToolKey{}).([]string)
	if bodyLimit > 0 && socketOut == nil {
		captured = requestlog.NewCapture(true, bodyLimit)
		w = captureWriter{w, captured}
	}
	var streaming bool
	_ = json.Unmarshal(payload["stream"], &streaming)
	logger.DebugContext(ctx, "model relay started", "streaming", streaming, "title_request", titleRequest)
	var speed *speedWindow
	markChunk := func(now time.Time) {
		if logID == 0 {
			return
		}
		if speed == nil {
			speed = &speedWindow{}
			s.requestSpeeds.Store(logID, speed)
		}
		speed.add(now)
	}
	if streaming && logID != 0 {
		speed = &speedWindow{}
		s.requestSpeeds.Store(logID, speed)
	}
	status, state := 500, "failed"
	var failureCode string
	var responseDelivered bool
	var candidateAttempts int
	var attempts []requestlog.Attempt
	var usage *requestlog.Usage
	var successful *requestlog.Upstream
	var tps *float64
	var finalAttempt *attemptWriter
	defer func() {
		if socketOut != nil && socketOut.err == nil {
			socketOut.err = socketOut.finish()
		}
		finished := time.Now()
		finishedAt := finished.UnixMilli()
		finishRequest(finishedAt)
		// Closing a fully delivered in-process response can cancel its context
		// before its log is finalized.
		if titleRequest && !responseDelivered && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			status, state, successful, tps = http.StatusGatewayTimeout, "failed", nil, nil
			failureCode = "conversation_title_timeout"
			if len(attempts) == 0 || attempts[len(attempts)-1].Result != "canceled" {
				attempts = append(attempts, requestlog.Attempt{DurationMs: finishedAt - startedAt})
			}
			attempt := &attempts[len(attempts)-1]
			attempt.Status, attempt.Result = status, state
			attempt.Errors = append(attempt.Errors, requestlog.AttemptError{
				At: finishedAt, DurationMs: attempt.DurationMs, Status: status,
				Code: "conversation_title_timeout", Message: "Conversation title generation timed out",
			})
		} else if (!responseDelivered && ctx.Err() != nil) || (socketOut != nil && socketOut.err != nil) {
			state, successful, tps = "canceled", nil, nil
		}
		if socket != nil && state != "succeeded" && prevID != "" {
			socket.remove(chainKey{account, alias, prevID})
		}
		level := slog.LevelDebug
		if state == "failed" && status >= 500 {
			level = slog.LevelWarn
		}
		if timeout := requestFailure.timeout; state == "failed" && timeout != nil {
			failureCode = "upstream_timeout"
			logger = logger.With("timeout_stage", timeout.Stage, "timeout_source", timeout.Source, "timeout", timeout.Duration)
		}
		logger.Log(ctx, level, "model relay finished", "status", status, "state", state,
			"failure_code", failureCode, "candidate_attempts", candidateAttempts, "duration", finished.Sub(started))
		if logID == 0 {
			return
		}
		defer s.requestSpeeds.Delete(logID)
		var output *requestlog.Body
		if bodyLimit > 0 {
			var body requestlog.Body
			switch {
			case privateResponse:
				body.State = requestlog.StatePrivate
			case socketOut != nil && len(socketOut.finalError) > 0:
				body = jsonLogBody(socketOut.finalError, bodyLimit)
			case finalAttempt != nil && finalAttempt.stream():
				body = finalAttempt.streamLogBody()
			case captured != nil:
				body = captured.Body("")
				if body.State == requestlog.StateSaved {
					body = jsonLogBody(body.Data, bodyLimit)
				}
			default:
				body.State = requestlog.StateNoFinal
			}
			if state == "canceled" && (body.State == requestlog.StateEmpty || body.State == requestlog.StateNoFinal) {
				body.State = requestlog.StateInterrupted
			}
			output = &body
		}
		var amount *string
		if state == "succeeded" {
			if effectivePrice != nil && !warmup {
				amount = effectivePrice.amount(usage)
			} else {
				zero := "0"
				amount = &zero
			}
		}
		finalize := func() error {
			done, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.Auth.Settings.Limits().PersistTimeout)
			defer cancel()
			return s.logs.FinishPriced(done, logID, finishedAt, state, status, attempts, usage, successful, tps, output, recordAlias, amount, wallet)
		}
		finishErr := finalize()
		if finishErr != nil && wallet != nil && !errors.Is(finishErr, billing.ErrCurrency) && !errors.Is(finishErr, billing.ErrInvalid) {
			finishErr = finalize()
		}
		if finishErr != nil {
			logger.WarnContext(context.WithoutCancel(ctx), "model request log finish failed", "error_type", fmt.Sprintf("%T", finishErr))
		}
	}()
	persistAttempts := func(values []requestlog.Attempt) {
		if logID != 0 && ctx.Err() == nil {
			if err := s.logs.RecordAttempts(ctx, logID, values); err != nil {
				logger.WarnContext(ctx, "model request attempt log failed", "error_type", fmt.Sprintf("%T", err))
			}
		}
	}
	fail := func(code int, key, message string) {
		if titleRequest && ctx.Err() != nil {
			return
		}
		status = code
		failureCode = key
		if desktop {
			w.Header().Set(apperror.HTTPCodeHeader, key)
		}
		requestFailure.record(code, key)
		requestFailure.forwardRetryHeaders(w.Header())
		if len(attempts) == 0 || attempts[len(attempts)-1].Status != code {
			attempts = append(attempts, requestlog.Attempt{Status: code, Result: "failed", Errors: []requestlog.AttemptError{{At: time.Now().UnixMilli(), Status: code, Code: key, Message: message}}})
		}
		if err := writeError(w, code, key, message); titleRequest && err == nil {
			responseDelivered = true
		}
	}
	if !valid {
		var tooLarge *http.MaxBytesError
		var timeout net.Error
		if errors.As(readErr, &timeout) && timeout.Timeout() {
			fail(http.StatusRequestTimeout, "request_timeout", "Timed out reading the request body")
			return
		}
		if errors.As(readErr, &tooLarge) {
			fail(http.StatusRequestEntityTooLarge, "request_too_large", limitMessage)
			return
		}
		fail(400, "invalid_request", "A valid model and JSON request body are required")
		return
	}
	if ent.IsNotFound(err) || errors.Is(err, ErrModel) {
		fail(404, "model_not_found", "Model is unavailable")
		return
	}
	if err != nil {
		fail(503, "catalog_error", "Could not read the model route")
		return
	}
	if desktop {
		if code, message := value.validateDesktopInput(payload); code != "" {
			fail(http.StatusBadRequest, code, message)
			return
		}
		if s.ModelDemo {
			finalAttempt = newAttemptWriter(w, alias)
			finalAttempt.logLimit = bodyLimit
			writeDesktopDemo(finalAttempt, streaming, predict)
			status, state = http.StatusOK, "succeeded"
			if finalAttempt.writeErr != nil {
				state = "canceled"
			}
			return
		}
	}
	if len(value.Candidates) == 0 {
		fail(503, "upstream_unavailable", "The model has no configured upstream")
		return
	}
	if invalidCode != "" {
		fail(400, invalidCode, invalidMessage)
		return
	}
	if wallet != nil && logErr != nil {
		if errors.Is(logErr, billing.ErrInsufficient) {
			fail(http.StatusPaymentRequired, "insufficient_credit", "Insufficient quota and balance")
		} else {
			fail(http.StatusServiceUnavailable, "billing_unavailable", "Billing could not be verified. Try again later.")
		}
		return
	}
	if warmup {
		if !socketOut.warmup(socket, account, alias, payload, previous) {
			fail(400, "invalid_request", "A valid input is required to warm up a response")
			return
		}
		status, state = http.StatusOK, "succeeded"
		return
	}
	expectedRevision := value.Revision
	advance := func(position int) {
		if len(order) < 2 {
			return
		}
		next := order[(position+1)%len(order)]
		updated, err := s.advanceTarget(ctx, alias, next, expectedRevision)
		if err != nil {
			logger.WarnContext(ctx, "model relay candidate update failed", "error_type", fmt.Sprintf("%T", err))
			return
		}
		if updated {
			expectedRevision++
		}
	}
	logAttempt := func(position int, attempt requestlog.Attempt, fallback bool) {
		logger.DebugContext(ctx, "model relay candidate finished", "candidate", position+1, "channel_id", attempt.Channel,
			"upstream_protocol", attempt.Protocol, "status", attempt.Status, "state", attempt.Result,
			"duration_ms", attempt.DurationMs, "fallback", fallback)
	}
	for position, target := range order {
		requestFailure.reset()
		candidateAttempts++
		candidate := target.Candidate
		started := time.Now()
		dest, err := s.destination(ctx, candidate, family)
		last := position == len(order)-1
		attempt := requestlog.Attempt{Channel: candidate.ChannelID, ChannelName: dest.channelName, Model: candidate.Model, KeyID: candidate.KeyID, KeyName: dest.keyName, Protocol: string(dest.upstream.Protocol)}
		recordError := func(code int, kind, message string) {
			requestFailure.record(code, kind)
			if omitBodies && requestFailure.timeout == nil {
				kind, message = "upstream_error", "Model request failed"
			}
			at := time.Now()
			attempt.Errors = append(attempt.Errors, requestlog.AttemptError{At: at.UnixMilli(), DurationMs: at.Sub(started).Milliseconds(), Status: code, Code: kind, Message: boundedError(message)})
			preview := attempt
			preview.Status, preview.Result, preview.DurationMs = code, "failed", at.Sub(started).Milliseconds()
			persistAttempts(append(attempts, preview))
		}
		if err != nil {
			recordError(503, "upstream_unavailable", "The channel or key is unavailable")
			attempt.Result, attempt.Status, attempt.DurationMs = "unavailable", 503, time.Since(started).Milliseconds()
			attempts = append(attempts, attempt)
			logAttempt(position, attempt, !last)
			advance(position)
			if !last {
				continue
			}
			fail(503, "upstream_unavailable", "The model provider is unavailable")
			return
		}
		native := string(dest.upstream.Protocol) == family
		if native && family == "responses" && !model.SupportsCodeModeSource(candidate.Model, dest.upstream.BaseURL) && requestsCodeModeSource(payload) {
			native = false
		}
		if dest.codexAccount != "" {
			dest.account, dest.alias = account, alias
			dest.session = r.Header.Get("Session-Id")
			if dest.session == "" {
				dest.session = r.Header.Get("Session_id")
			}
			if socket != nil {
				dest.session = socket.session
			} else if dest.session == "" {
				_ = json.Unmarshal(payload["prompt_cache_key"], &dest.session)
				if dest.session == "" && internal {
					dest.session = logging.RunID(ctx)
				}
			}
		}
		binding := dest.binding()
		// A channel edit can retain the candidate IDs but change its endpoint,
		// protocol or cache key. Check the exact destination used for dispatch.
		if predict && sourceBinding != fmt.Sprintf("%x", binding) {
			fail(404, "model_not_found", "Model is unavailable")
			return
		}
		body := clonePayload(payload)
		if prevID != "" && (!native || binding != previous.binding || !previous.native || dest.codexAccount != "") {
			if !previous.replayable || previous.opaque && binding != previous.binding || !replay(body, previous) {
				recordError(400, "previous_response_not_found", "The fallback provider could not resume the context")
				attempt.Status, attempt.Result, attempt.DurationMs = 400, "failed", time.Since(started).Milliseconds()
				attempts = append(attempts, attempt)
				logAttempt(position, attempt, false)
				fail(400, "previous_response_not_found", "The fallback provider could not resume the context. Send the complete context again.")
				return
			}
		}
		if !native {
			check, _ := json.Marshal(body)
			if err := corerelay.ValidateConversion(r.URL.Path, check, dest.upstream.Protocol); err != nil {
				fail(400, "conversion_error", err.Error())
				return
			}
		}
		tap := newAttemptWriter(w, alias)
		if suggestion != nil && !predict {
			suggestion.Route = fmt.Sprintf("%s.%x", candidate.suggestionID(), binding)
			if desktop {
				tap.Header().Set(appwire.SuggestionRouteHeader, suggestion.Route)
			}
		}
		tap.requestFailure, tap.desktop = requestFailure, desktop
		if r.URL.Path == "/v1/responses" {
			tap.previousID = prevID
		}
		tap.chat = family == "completions"
		if tap.chat {
			_ = json.Unmarshal(body["n"], &tap.choices)
		}
		tap.logLimit = bodyLimit
		if bodyLimit > 0 && family == "completions" {
			tap.logCompletion = newChatLogCompletion(bodyLimit)
		}
		if bodyLimit > 0 && internal && family == "responses" {
			tap.privateResponseTools = privateResponseTools
		}
		if tap.chat && native && streaming {
			if wallet != nil {
				tap.hideBillingUsage = requestBillingUsage(body)
			} else {
				var options struct {
					IncludeUsage bool `json:"include_usage"`
				}
				_ = json.Unmarshal(body["stream_options"], &options)
				tap.hideBillingUsage = !options.IncludeUsage
			}
		}
		if internal && family == "responses" {
			if capture, ok := ctx.Value(reasoningKey{}).(*ReasoningCapture); ok {
				tap.reasoning = &responseReasoning{
					capture: capture, items: make(map[string]*reasoningParts), thinking: make(map[string]bool),
				}
			}
		}
		var firstChunk time.Time
		tap.chunk = func() {
			now := time.Now()
			if firstChunk.IsZero() {
				firstChunk = now
				attempt.FirstOutputAt = new(now.UnixMilli())
			}
			markChunk(now)
		}
		tap.reportError = recordError
		dest.timeouts = outputTimeouts(limits, dest.limits, value.Limits)
		dest.maxBytes = limits.ModelRequestBytes
		if !internal {
			dest.publicPrompt = value.AllRequestsPrompt
		}
		result := s.try(r, body, value, dest, native, skipDefaultInstructions, tap)
		privateResponse = privateResponse || tap.privateResponse
		if titleRequest && ctx.Err() != nil {
			result.state, result.retry = "canceled", false
		}
		if socketOut != nil && result.state == "succeeded" && !tap.stream() {
			recordError(502, "invalid_stream", "The upstream did not return a Responses event stream")
			result = attemptResult{502, "failed", true}
		}
		var rejection Failure
		if result.state == "failed" {
			rejection = tap.publicRejection()
			if rejection.Code == model.MissingReasoningCode {
				result.status, result.retry = rejection.HTTPStatus, !tap.committed
			} else if rejection.Code != "" && !tap.committed {
				result.retry = false
			}
		}
		finished := time.Now()
		status = result.status
		usage = tap.usage
		attempt.DurationMs = finished.Sub(started).Milliseconds()
		if !firstChunk.IsZero() {
			attempt.OutputMs = new(finished.Sub(firstChunk).Milliseconds())
		}
		attempt.Status, attempt.Result = status, result.state
		tooLarge := (desktop || tap.localTooLarge) && rejection.Code == "" && status == http.StatusRequestEntityTooLarge && !tap.committed
		sizeMessage := "The model request exceeds the upstream size limit"
		if tap.localTooLarge {
			sizeMessage = limitMessage
		}
		if tooLarge {
			recordError(status, "request_too_large", sizeMessage)
		} else if result.state == "failed" && len(attempt.Errors) == 0 {
			recordError(status, "upstream_error", "Model request failed")
		}
		attempts = append(attempts, attempt)
		if tooLarge {
			fail(status, "request_too_large", sizeMessage)
			return
		}
		if result.state == "succeeded" {
			requestFailure.Store(nil)
			successful = &requestlog.Upstream{Channel: candidate.ChannelID, ChannelName: dest.channelName, KeyID: candidate.KeyID, KeyName: dest.keyName, Model: candidate.Model, Protocol: attempt.Protocol}
			if tap.stream() {
				tps = outputRate(usage, firstChunk, finished)
			} else {
				tps = outputRate(usage, started, finished)
			}
		}
		if result.retry && ctx.Err() == nil {
			advance(position)
			if !tap.committed && !last {
				logAttempt(position, attempt, true)
				continue
			}
		}
		logAttempt(position, attempt, false)
		state = result.state
		if state == "canceled" {
			if tap.committed {
				finalAttempt = tap
			}
			return
		}
		if result.state == "failed" && tap.committed && !tap.failed && tap.stream() {
			tap.emitFailure()
		}
		if !tap.committed && requestFailure.timeout != nil {
			fail(status, "upstream_timeout", requestFailure.timeout.Error())
			return
		}
		if rejection.Code != "" && !tap.committed {
			fail(rejection.HTTPStatus, rejection.Code, rejection.Message)
			return
		}
		if !tap.committed && (result.retry || (result.status >= 400 && result.status != tap.status)) {
			message := "The upstream rejected the model request"
			if result.retry {
				message = "The model provider is unavailable"
			}
			if errors := attempt.Errors; len(errors) > 0 {
				switch code := errors[len(errors)-1].Code; code {
				case "context_length_exceeded", "previous_response_not_found", "content_policy_violation":
					fail(status, code, describeFailure(status, code).Message)
					return
				}
			}
			fail(status, "upstream_error", message)
			return
		}
		finalAttempt = tap
		tap.commit()
		if tap.writeErr != nil {
			state, successful, tps = "canceled", nil, nil
		} else if titleRequest && !tap.stream() || state == "succeeded" && tap.terminal {
			responseDelivered = true
		}
		if !predict && !omitBodies && state == "succeeded" && family == "responses" && tap.responseID != "" && r.URL.Path != "/v1/responses/compact" {
			key := chainKey{account, alias, tap.responseID}
			storeFlag := string(body["store"])
			if socket != nil && storeFlag != "true" {
				socket.put(key, makeContinuation(body, previous, binding, false, tap.output))
			} else if storeFlag != "false" {
				s.chains.put(key, makeContinuation(body, previous, binding, native, tap.output))
			}
		}
		return
	}
}

func requestBillingUsage(body map[string]json.RawMessage) bool {
	var options map[string]json.RawMessage
	if raw := body["stream_options"]; len(raw) > 0 && json.Unmarshal(raw, &options) != nil {
		return false
	}
	if options == nil {
		options = make(map[string]json.RawMessage)
	}
	if raw, ok := options["include_usage"]; ok {
		var includeUsage bool
		if json.Unmarshal(raw, &includeUsage) != nil || includeUsage {
			return false
		}
	}
	options["include_usage"] = json.RawMessage("true")
	body["stream_options"], _ = json.Marshal(options)
	return true
}

func hasDeveloperPrefix(input json.RawMessage) bool {
	decoder := json.NewDecoder(bytes.NewReader(input))
	first, err := decoder.Token()
	if err != nil || first != json.Delim('[') {
		return false
	}
	var message struct{ Role string }
	return decoder.Decode(&message) == nil && message.Role == "developer"
}

func requestsCodeModeSource(payload map[string]json.RawMessage) bool {
	var tools []struct{ Type, Name string }
	if !bytes.Contains(payload["tools"], []byte("codemode")) || json.Unmarshal(payload["tools"], &tools) != nil {
		return false
	}
	for _, tool := range tools {
		if tool.Type == "custom" && tool.Name == "codemode" {
			return true
		}
	}
	return false
}

func clonePayload(input map[string]json.RawMessage) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(input))
	for key, value := range input {
		out[key] = value
	}
	return out
}

type attemptResult struct {
	status int
	state  string
	retry  bool
}

func outputTimeouts(system runtimesettings.Limits, channel runtimesettings.ChannelLimits, overrides runtimesettings.ModelLimits) model.OutputTimeouts {
	limits := channel.Resolve(system, overrides)
	waitSource := "provider default"
	if overrides.UpstreamHeaderTimeout > 0 {
		waitSource = "model wait"
	} else if channel.UpstreamHeaderTimeout > 0 {
		waitSource = "provider wait"
	}
	idleSource := waitSource
	if overrides.UpstreamIdleTimeout > 0 {
		idleSource = "model output idle"
	} else if overrides.UpstreamHeaderTimeout == 0 && channel.UpstreamIdleTimeout > 0 {
		idleSource = "provider output idle"
	}
	return model.OutputTimeouts{Wait: limits.UpstreamHeaderTimeout, Idle: limits.UpstreamIdleTimeout, WaitSource: waitSource, IdleSource: idleSource}
}

func retryable(status int) bool {
	return status == 401 || status == 403 || status == 429 || status >= 500
}

func (s *Service) try(r *http.Request, body map[string]json.RawMessage, value Model, dest destination, native, skipDefaultInstructions bool, out *attemptWriter) attemptResult {
	upstream := dest.upstream
	requestFailure := out.requestFailure
	doer := &attemptClient{service: s, client: modelClient(), dest: dest, cap: value.MaxOutput,
		skipDefaultInstructions: skipDefaultInstructions, reportError: out.reportError, requestFailure: requestFailure}
	upstream.HTTPClient = doer
	raw, _ := json.Marshal(body)
	if len(raw) > dest.maxBytes {
		out.localTooLarge = true
		return attemptResult{http.StatusRequestEntityTooLarge, "failed", false}
	}
	r = newRequest(r, raw)
	if native {
		request, err := http.NewRequestWithContext(r.Context(), http.MethodPost, upstream.BaseURL+strings.TrimPrefix(r.URL.Path, "/v1"), bytes.NewReader(raw))
		if err != nil {
			return attemptResult{502, "failed", true}
		}
		for _, name := range []string{"Accept", "OpenAI-Beta", "OpenAI-Organization", "OpenAI-Project", "User-Agent"} {
			if val := r.Header.Values(name); len(val) > 0 {
				request.Header[name] = slices.Clone(val)
			}
		}
		request.Header.Set("Content-Type", "application/json")
		if upstream.APIKey != "" {
			request.Header.Set("Authorization", "Bearer "+upstream.APIKey)
		}
		response, err := doer.Do(request)
		if doer.tooLarge {
			out.localTooLarge = true
			return attemptResult{http.StatusRequestEntityTooLarge, "failed", false}
		}
		if err != nil {
			return doer.interrupted()
		}
		if r.URL.Path == "/v1/responses/compact" && slices.Contains([]int{404, 405, 501}, response.StatusCode) {
			response.Body.Close()
			requestFailure.reset()
			requestFailure.record(400, "conversion_error")
			writeError(out, 400, "conversion_error", "The upstream does not support responses/compact")
			out.finish()
			return attemptResult{400, "failed", false}
		} else {
			defer response.Body.Close()
			contentType := response.Header.Get("Content-Type")
			if contentType != "" {
				out.Header().Set("Content-Type", contentType)
			}
			out.WriteHeader(response.StatusCode)
			if response.StatusCode < 200 || response.StatusCode >= 300 {
				writeError(out, response.StatusCode, "upstream_error", "The upstream rejected the model request")
			} else if strings.Contains(contentType, "text/event-stream") {
				if err := out.readStream(response.Body); err != nil {
					doer.failed = true
				}
			} else {
				out.Header().Set("Content-Type", "application/json")
				data, err := io.ReadAll(response.Body)
				if err != nil || !json.Valid(data) {
					doer.failed = true
					if err == nil && out.reportError != nil {
						out.reportError(502, "invalid_upstream_response", "The upstream did not return a valid JSON body")
					}
				} else {
					_, _ = out.Write(data)
				}
			}
		}
	} else {
		corerelay.Converter{MaxRequestBodyBytes: dest.maxBytes}.ServeHTTP(out, r, out.alias, upstream)
		if doer.tooLarge {
			out.localTooLarge = true
			return attemptResult{http.StatusRequestEntityTooLarge, "failed", false}
		}
	}
	out.finish()
	if doer.usage != nil {
		out.usage = doer.usage
	}
	status := out.status
	if status == 0 {
		status = 200
	}
	if r.Context().Err() != nil && (!out.terminal || !out.committed) || out.writeErr != nil {
		return attemptResult{status, "canceled", false}
	}
	if doer.failed || out.streamBroken() {
		if !doer.failed && out.streamBroken() && out.reportError != nil {
			out.reportError(502, "upstream_stream_interrupted", "The upstream response stream was interrupted")
		}
		return doer.interrupted()
	}
	if doer.status >= 400 {
		return attemptResult{doer.status, "failed", retryable(doer.status)}
	}
	if out.failed {
		if status < 400 {
			status = 400
			if out.retryStream {
				status = 502
			}
		}
		if doer.streamFailure.status != 0 {
			return doer.interrupted()
		}
		return attemptResult{status, "failed", out.retryStream && !doer.started}
	}
	if status < 200 || status >= 300 {
		return attemptResult{status, "failed", false}
	}
	return attemptResult{status, "succeeded", false}
}

func (c *attemptClient) interrupted() attemptResult {
	status := c.streamFailure.status
	if status == 0 {
		status = http.StatusBadGateway
	}
	return attemptResult{status, "failed", !c.started && retryable(status)}
}

type attemptClient struct {
	streamFailure           upstreamFailure
	service                 *Service
	started                 bool
	client                  *http.Client
	watch                   *model.OutputWatch
	dest                    destination
	cap                     int64
	skipDefaultInstructions bool
	status                  int
	failed                  bool
	tooLarge                bool
	usage                   *requestlog.Usage
	reportError             func(int, string, string)
	requestFailure          *failureRequest
}

func (c *attemptClient) reportTimeout(timeout *model.OutputTimeoutError) {
	c.requestFailure.timeout = timeout
	c.reportError(http.StatusBadGateway, "upstream_timeout", timeout.Error())
}

func (c *attemptClient) checkSize(raw []byte) error {
	if len(raw) > c.dest.maxBytes {
		c.tooLarge = true
		return &http.MaxBytesError{Limit: int64(c.dest.maxBytes)}
	}
	return nil
}

// Apply the prefix to the final wire request, outside replay and failover history.
func (d destination) prependPublicPrompt(input map[string]json.RawMessage) {
	if strings.TrimSpace(d.publicPrompt) == "" {
		return
	}
	field := "messages"
	if d.upstream.Protocol == corerelay.ProtocolResponses {
		field = "instructions"
		var instructions string
		if raw := input[field]; raw == nil || json.Unmarshal(raw, &instructions) == nil {
			input[field], _ = json.Marshal(prompt.WithModelInstructions(instructions, d.publicPrompt, ""))
			return
		}
	}
	var messages []json.RawMessage
	if json.Unmarshal(input[field], &messages) != nil {
		return
	}
	prefix, _ := json.Marshal(map[string]string{"role": "developer", "content": d.publicPrompt})
	input[field], _ = json.Marshal(slices.Insert(messages, 0, prefix))
}

func (c *attemptClient) Do(r *http.Request) (*http.Response, error) {
	raw, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, int64(c.dest.maxBytes)))
	r.Body.Close()
	if err != nil {
		var tooLarge *http.MaxBytesError
		c.tooLarge = errors.As(err, &tooLarge)
		return nil, err
	}
	var input map[string]json.RawMessage
	if json.Unmarshal(raw, &input) != nil || input == nil {
		return nil, errors.New("invalid upstream request")
	}
	input["model"], _ = json.Marshal(c.dest.candidate.Model)
	for key, value := range c.dest.params {
		if key == "instructions" && c.skipDefaultInstructions {
			continue
		}
		if _, exists := input[key]; exists && (key == "reasoning" || key == "reasoning_effort" || key == "instructions") {
			continue
		}
		input[key] = value
	}
	c.dest.prependPublicPrompt(input)
	if model.IsSuggestion(r.Context()) && (input["tools"] != nil || input["tool_choice"] != nil) {
		input["tool_choice"] = json.RawMessage(`"none"`)
	}
	if c.cap > 0 && !strings.HasSuffix(r.URL.Path, "/responses/compact") {
		if c.dest.upstream.Protocol == corerelay.ProtocolResponses {
			capField(input, "max_output_tokens", c.cap, true)
		} else {
			if _, ok := input["max_completion_tokens"]; ok {
				capField(input, "max_completion_tokens", c.cap, true)
				capField(input, "max_tokens", c.cap, false)
			} else {
				capField(input, "max_tokens", c.cap, true)
			}
		}
	}
	raw, err = json.Marshal(input)
	if err != nil {
		return nil, err
	}
	if err := c.checkSize(raw); err != nil {
		return nil, err
	}
	request := newRequest(r, raw)
	request.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(raw)), nil }
	request.Header.Del("Content-Length")
	applyHeaders(request, c.dest.upstream.Headers)
	c.watch = c.dest.timeouts.Start(request.Context())
	var response *http.Response
	codex := c.dest.codexAccount != ""
	aggregate := codex && !strings.HasSuffix(request.URL.Path, "/compact") && string(input["stream"]) != "true"
	if codex {
		response, err = c.doCodex(request.WithContext(c.watch.Context()), input)
	} else {
		response, err = c.client.Do(c.watch.Request(request))
	}
	c.failed = err != nil
	if err != nil {
		defer c.watch.Close()
		if cause := c.watch.Err(); cause != nil {
			err = cause
		}
		if c.reportError != nil && r.Context().Err() == nil && !c.tooLarge {
			var timeout *model.OutputTimeoutError
			if errors.As(err, &timeout) {
				c.reportTimeout(timeout)
			} else {
				c.reportError(502, "upstream_connection_error", "Could not connect to the upstream")
			}
		}
		return response, err
	}
	c.status = response.StatusCode
	if c.requestFailure != nil {
		c.requestFailure.setHeaders(response.Header)
	}
	if response.StatusCode >= 400 && c.reportError != nil {
		prefix, err := io.ReadAll(io.LimitReader(response.Body, 64<<10))
		if err != nil {
			_ = response.Body.Close()
			response.Body = io.NopCloser(bytes.NewReader(prefix))
		} else {
			response.Body = &replayedBody{Reader: io.MultiReader(bytes.NewReader(prefix), response.Body), Closer: response.Body}
		}
		failure := upstreamError(prefix)
		if c.requestFailure != nil {
			c.requestFailure.upstream = upstreamFailure{status: response.StatusCode, code: failure.classifiedCode(response.StatusCode), kind: failure.Type}
		}
		c.reportError(response.StatusCode, failure.code(), boundedError(failure.Message))
	}
	body := &watchedBody{
		client: c, parent: r.Context(),
		sse: strings.Contains(response.Header.Get("Content-Type"), "text/event-stream"),
	}
	body.ReadCloser = c.watch.Body(response, body.observe)
	response.Body = body
	if aggregate && response.StatusCode == http.StatusOK {
		data, err := corerelay.AggregateResponses(body)
		_ = body.Close()
		if err != nil {
			report := !c.failed
			c.failed = true
			if report && c.reportError != nil {
				if failure := c.streamFailure; failure.status != 0 {
					c.reportError(failure.status, failure.code, describeFailure(failure.status, failure.code).Message)
				} else {
					c.reportError(502, "upstream_stream_interrupted", "Invalid or interrupted Codex response")
				}
			}
			return nil, err
		}
		response.Header.Set("Content-Type", "application/json")
		response.Body = io.NopCloser(bytes.NewReader(data))
		response.ContentLength = int64(len(data))
	}
	return response, nil
}

type replayedBody struct {
	io.Reader
	io.Closer
}

type upstreamErrorBody struct {
	Code          json.RawMessage
	Type, Message string
}

func (e upstreamErrorBody) code() string {
	var code string
	_ = json.Unmarshal(e.Code, &code)
	if code == "" {
		code = e.Type
	}
	return boundedError(code)
}

func (e upstreamErrorBody) classifiedCode(status int) string {
	code := e.code()
	if model.IsContextOverflow(status, code, e.Message) {
		return "context_length_exceeded"
	}
	if model.IsMissingReasoning(status, code, e.Message) {
		return model.MissingReasoningCode
	}
	return code
}

func upstreamError(raw []byte) upstreamErrorBody {
	var value struct{ Error upstreamErrorBody }
	if json.Unmarshal(raw, &value) != nil {
		return upstreamErrorBody{Type: "upstream_http_error", Message: "The upstream returned an HTTP error"}
	}
	if value.Error.code() == "" {
		value.Error.Type = "upstream_http_error"
	}
	return value.Error
}

func boundedError(value string) string {
	if len(value) <= 2048 {
		return value
	}
	return strings.ToValidUTF8(value[:2048], "")
}

type watchedBody struct {
	io.ReadCloser
	client   *attemptClient
	parent   context.Context
	sse      bool
	finished bool
	terminal bool
}

func (b *watchedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err == io.EOF {
		b.recordIncompleteCompletion()
	}
	if err != nil && err != io.EOF && !b.client.failed && b.client.status < 400 {
		b.client.failed = true
		if b.client.reportError != nil && b.parent.Err() == nil {
			var timeout *model.OutputTimeoutError
			if errors.As(err, &timeout) {
				b.client.reportTimeout(timeout)
			} else {
				b.client.reportError(502, "upstream_stream_read_error", "Reading the upstream response was interrupted")
			}
		}
	}
	return n, err
}

func (b *watchedBody) observe(raw []byte) {
	if b.terminal {
		return
	}
	if b.client.dest.codexAccount != "" {
		b.client.started = true
	}
	if bytes.Equal(raw, []byte("[DONE]")) {
		b.terminal = true
		b.recordIncompleteCompletion()
		return
	}
	var data struct {
		Type         string
		Message      string
		Code, Status json.RawMessage
		Usage        json.RawMessage
		Error        *upstreamErrorBody
		Choices      []struct {
			FinishReason string `json:"finish_reason"`
		}
		Response struct {
			Status            string
			Usage             json.RawMessage
			Error             *upstreamErrorBody
			IncompleteDetails struct {
				Reason string
			} `json:"incomplete_details"`
		}
	}
	if json.Unmarshal(raw, &data) != nil {
		return
	}
	switch data.Type {
	case "response.completed", "response.incomplete", "response.failed", "response.done", "error":
		b.terminal = true
	}
	usage := parseUsage(data.Usage)
	if usage == nil {
		usage = parseUsage(data.Response.Usage)
	}
	if usage != nil {
		b.client.usage = usage
	}
	if model.ContextFinishError(data.Response.IncompleteDetails.Reason) != nil {
		data.Error = &upstreamErrorBody{Type: "context_length_exceeded"}
	}
	for _, choice := range data.Choices {
		b.finished = b.finished || choice.FinishReason != ""
		if model.ContextFinishError(choice.FinishReason) != nil {
			data.Error = &upstreamErrorBody{Type: "context_length_exceeded"}
		}
	}
	failure := data.Error
	if data.Type == "response.failed" || data.Response.Status == "failed" {
		failure = data.Response.Error
	}
	if failure == nil && (data.Type == "error" || data.Type == "response.failed" || data.Response.Status == "failed") {
		failure = &upstreamErrorBody{Code: data.Code, Message: data.Message}
	}
	if failure == nil {
		return
	}
	var status int
	_ = json.Unmarshal(data.Status, &status)
	b.client.streamFailure = classifyStreamFailure(status, *failure)
	if request := b.client.requestFailure; request != nil && request.upstream.code == "" {
		request.upstream = b.client.streamFailure
		if request.upstream.code == model.MissingReasoningCode && b.client.reportError != nil {
			b.client.reportError(request.upstream.status, failure.code(), failure.Message)
		}
		// The SDK distinguishes an explicit HTTP status from an unclassified stream error.
		if status == 0 && request.upstream.status == http.StatusBadGateway {
			request.upstream.status = 0
		}
	}
}

func (b *watchedBody) recordIncompleteCompletion() {
	request := b.client.requestFailure
	if b.sse && !b.finished && b.client.dest.upstream.Protocol == corerelay.ProtocolCompletions &&
		request != nil && request.upstream.code == "" && b.parent.Err() == nil {
		request.upstream.code = "upstream_stream_interrupted"
	}
}

func capField(input map[string]json.RawMessage, key string, cap int64, add bool) {
	var requested int64
	raw, exists := input[key]
	if (!exists || string(raw) == "null") && !add {
		return
	}
	if !exists || string(raw) == "null" || (json.Unmarshal(raw, &requested) == nil && requested > cap) {
		input[key], _ = json.Marshal(cap)
	}
}
