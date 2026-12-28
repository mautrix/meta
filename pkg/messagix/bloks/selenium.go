package bloks

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"go.mau.fi/util/exmime"
	"go.mau.fi/util/l10n"
	"go.mau.fi/util/random"
	"maunium.net/go/mautrix/bridgev2"
	"maunium.net/go/mautrix/event"

	"go.mau.fi/mautrix-meta/pkg/messagix/loginerrors"
	"go.mau.fi/mautrix-meta/pkg/messagix/types"
)

func (bb *BloksBundle) FindDescendant(pred func(*BloksTreeComponent) bool) *BloksTreeComponent {
	return bb.Layout.Payload.Tree.FindDescendant(pred)
}

func (bb *BloksBundle) FindDescendantIncludingEmbedded(pred func(*BloksTreeComponent) bool) *BloksTreeComponent {
	res := bb.Layout.Payload.Tree.FindDescendant(pred)
	if res != nil {
		return res
	}
	for _, embedded := range bb.Layout.Payload.Embedded {
		res := embedded.Contents.FindDescendant(pred)
		if res != nil {
			return res
		}
	}
	return nil
}

func (bb *BloksBundle) FindDescendants(pred func(*BloksTreeComponent) bool) []*BloksTreeComponent {
	return bb.Layout.Payload.Tree.FindDescendants(pred)
}

func (btn *BloksTreeNode) FindDescendant(pred func(*BloksTreeComponent) bool) *BloksTreeComponent {
	if btn == nil {
		return nil
	}
	if comp, ok := btn.BloksTreeNodeContent.(*BloksTreeComponent); ok {
		return comp.FindDescendant(pred)
	}
	if comps, ok := btn.BloksTreeNodeContent.(*BloksTreeComponentList); ok {
		for _, comp := range *comps {
			if match := comp.FindDescendant(pred); match != nil {
				return match
			}
		}
	}
	return nil
}

func (btn *BloksTreeNode) FindDescendants(pred func(*BloksTreeComponent) bool) []*BloksTreeComponent {
	if btn == nil {
		return nil
	}
	if comp, ok := btn.BloksTreeNodeContent.(*BloksTreeComponent); ok {
		return comp.FindDescendants(pred)
	}
	if comps, ok := btn.BloksTreeNodeContent.(*BloksTreeComponentList); ok {
		matches := []*BloksTreeComponent{}
		for _, comp := range *comps {
			matches = append(matches, comp.FindDescendants(pred)...)
		}
		return matches
	}
	return nil
}

func (comp *BloksTreeComponent) FindDescendant(pred func(*BloksTreeComponent) bool) *BloksTreeComponent {
	if comp == nil {
		return nil
	}
	if pred(comp) {
		return comp
	}
	for _, key := range slices.Sorted(maps.Keys(comp.Attributes)) {
		if match := comp.Attributes[key].FindDescendant(pred); match != nil {
			return match
		}
	}
	return nil
}

func (comp *BloksTreeComponent) FindDescendants(pred func(*BloksTreeComponent) bool) []*BloksTreeComponent {
	if comp == nil {
		return nil
	}
	if pred(comp) {
		return []*BloksTreeComponent{comp}
	}
	matches := []*BloksTreeComponent{}
	for _, key := range slices.Sorted(maps.Keys(comp.Attributes)) {
		matches = append(matches, comp.Attributes[key].FindDescendants(pred)...)
	}
	return matches
}

func (comp *BloksTreeComponent) FindAncestor(pred func(*BloksTreeComponent) bool) *BloksTreeComponent {
	for comp != nil {
		if pred(comp) {
			return comp
		}
		comp = comp.parent
	}
	return nil
}

func (comp *BloksTreeComponent) FindCousin(pred func(*BloksTreeComponent) bool) (found *BloksTreeComponent) {
	comp.FindAncestor(func(comp *BloksTreeComponent) bool {
		found = comp.FindDescendant(pred)
		return found != nil
	})
	return
}

func (comp *BloksTreeComponent) FindContainingButton() *BloksTreeComponent {
	return comp.FindCousin(func(comp *BloksTreeComponent) bool {
		for _, prop := range []BloksAttributeID{"on_click", "on_touch_down", "on_touch_up"} {
			if comp.Attributes[prop] != nil {
				return true
			}
		}
		return false
	})
}

func FilterByComponent(compids ...BloksComponentID) func(comp *BloksTreeComponent) bool {
	return func(comp *BloksTreeComponent) bool {
		return slices.Contains(compids, comp.ComponentID)
	}
}

func FilterByAttribute(compid BloksComponentID, attr BloksAttributeID, value string) func(comp *BloksTreeComponent) bool {
	return func(comp *BloksTreeComponent) bool {
		if comp.ComponentID != compid {
			return false
		}
		return comp.GetAttribute(attr) == value
	}
}

func FilterByAttributePrefix(compid BloksComponentID, attr BloksAttributeID, prefixes ...string) func(comp *BloksTreeComponent) bool {
	return func(comp *BloksTreeComponent) bool {
		if comp.ComponentID != compid {
			return false
		}
		value := comp.GetAttribute(attr)
		for _, prefix := range prefixes {
			if strings.HasPrefix(value, prefix) {
				return true
			}
		}
		return false
	}
}

func (comp *BloksTreeComponent) GetAttribute(name BloksAttributeID) string {
	if comp == nil {
		return ""
	}
	attr := comp.Attributes[name]
	if attr == nil {
		return ""
	}
	value, ok := attr.BloksTreeNodeContent.(*BloksTreeLiteral)
	if !ok {
		return ""
	}
	str, ok := value.BloksJavaScriptValue.(string)
	if !ok {
		return ""
	}
	return str
}

func (input *BloksTreeComponent) FillInput(ctx context.Context, interp *Interpreter, text string) error {
	if input == nil {
		return fmt.Errorf("no such input")
	}
	err := input.SetTextContent(text)
	if err != nil {
		return err
	}
	onChanged, ok := input.Attributes["on_text_change"].BloksTreeNodeContent.(*BloksTreeScript)
	if !ok {
		return fmt.Errorf("no on_text_change script")
	}
	_, err = interp.Evaluate(InterpBindThis(ctx, input), &onChanged.AST)
	if err != nil {
		return fmt.Errorf("on_text_change: %w", err)
	}
	return err
}

func (comp *BloksTreeComponent) GetScript(name BloksAttributeID) *BloksTreeScript {
	if comp == nil {
		return nil
	}
	elem, ok := comp.Attributes[name]
	if !ok {
		return nil
	}
	script, ok := elem.BloksTreeNodeContent.(*BloksTreeScript)
	if !ok {
		return nil
	}
	return script
}

func (comp *BloksTreeComponent) GetChildren(name BloksAttributeID) []*BloksTreeComponent {
	if comp == nil {
		return nil
	}
	elem, ok := comp.Attributes[name]
	if !ok {
		return nil
	}
	list, ok := elem.BloksTreeNodeContent.(*BloksTreeComponentList)
	if !ok {
		return nil
	}
	return *list
}

func (comp *BloksTreeComponent) GetDynamicAttribute(ctx context.Context, interp *Interpreter, name BloksAttributeID) string {
	if val := comp.GetAttribute(name); val != "" {
		return val
	}
	bind := comp.Attributes["on_bind"]
	if bind == nil {
		return ""
	}
	scripts, ok := bind.BloksTreeNodeContent.(*BloksTreeScriptSet)
	if !ok {
		return ""
	}
	script, ok := scripts.Scripts[name]
	if !ok {
		return ""
	}
	val, err := evalAs[string](ctx, interp, &script.AST, fmt.Sprintf("on_bind.%s", name))
	if err != nil {
		return ""
	}
	return val
}

func (button *BloksTreeComponent) TapButton(ctx context.Context, interp *Interpreter) error {
	if button == nil {
		return fmt.Errorf("no such button")
	}
	// First try on_click, if that's missing, try the on_touch handlers
	onClick := button.GetScript("on_click")
	if onClick != nil {
		_, err := interp.Evaluate(InterpBindThis(ctx, button), &onClick.AST)
		if err != nil {
			return fmt.Errorf("on_click: %w", err)
		}
		return nil
	}
	onTouchDown := button.GetScript("on_touch_down")
	onTouchUp := button.GetScript("on_touch_up")
	if onTouchDown != nil && onTouchUp != nil {
		_, err := interp.Evaluate(InterpBindThis(ctx, button), &onTouchDown.AST)
		if err != nil {
			return fmt.Errorf("on_touch_down: %w", err)
		}
		_, err = interp.Evaluate(InterpBindThis(ctx, button), &onTouchUp.AST)
		if err != nil {
			return fmt.Errorf("on_touch_up: %w", err)
		}
		return nil
	}
	return fmt.Errorf("couldn't find any event handlers on button")
}

type BrowserState string

// AFAD = Approve From Another Device
// TOTP = Time-Based One-Time Passcode
// MFA = Multi-Factor Authentication
// AP = Authentication Platform
const (
	StateUnknown                BrowserState = ""
	StateTestCaptcha            BrowserState = "test-captcha"
	StateInitialMessenger       BrowserState = "initial-messenger"
	StateInitialInstagram       BrowserState = "initial-instagram"
	StateLandingPage            BrowserState = "landing-page"
	StateEmailPasswordPage      BrowserState = "enter-email-and-password-page"
	StateAuthenticationConfirm  BrowserState = "authentication-confirmation-page"
	StateAuthenticationCodePage BrowserState = "authentication-code-page"
	StateDialog                 BrowserState = "dialog"
	StateAccountSelectionPage   BrowserState = "account-selection-page"
	StateAccountRecoveryPage    BrowserState = "account-recovery-page"
	StatePasswordFormPage       BrowserState = "password-form-page"
	StateCodeEntryPage          BrowserState = "enter-code-page"
	StateCaptchaPage            BrowserState = "captcha-page"
	StateReCaptchaPage          BrowserState = "recaptcha-page"
	StateMFALandingPage         BrowserState = "mfa-landing-page"
	StateChooseMFAPage          BrowserState = "choose-mfa-type-page"
	StateAFADPage               BrowserState = "afad-page"
	StateAFADPageWaiting        BrowserState = "afad-waiting"
	StateTOTPPage               BrowserState = "totp-page"
	StateOAuthPage              BrowserState = "oauth-page"
	StateSMSPage                BrowserState = "sms-page"
	StateSMSPageAfterSend       BrowserState = "sms-page-after-send"
	StateBackupCodePage         BrowserState = "backup-code-page"
	StateChooseContactPointPage BrowserState = "choose-contact-point-page"
	StateWhatsAppPage           BrowserState = "whatsapp-page"
	StateWhatsAppPageAfterSend  BrowserState = "whatsapp-page-after-send"
	StatePasskeyPage            BrowserState = "passkey"
	StateSilentCaptchaPage      BrowserState = "noop-captcha"
	StateSuggestedAccountPage   BrowserState = "suggested-account-page"
	StateAutoConfOptIn          BrowserState = "auto-conf-opt-in"
	StateSuccess                BrowserState = "success"
)

type BrowserConfig struct {
	Platform         types.Platform
	EncryptPassword  func(context.Context, string) (string, error)
	MakeBloksRequest func(context.Context, *BloksDoc, string, BloksParamsInner, string, string) (*BloksBundle, error)
	FetchAsset       func(ctx context.Context, url string) ([]byte, string, error)
	AttestationKey   *ecdsa.PrivateKey
}

type browserScreen struct {
	page             *BloksBundle
	state            BrowserState
	name             string
	tag              string
	afadInterval     time.Duration
	afadCallback     func(context.Context) error
	onDismiss        func(context.Context) error
	sheetID          uint64
	initialLocalVars map[BloksVariableID]*BloksScriptLiteral
}

type afadTimerState struct {
	interval time.Duration
	callback func(context.Context) error
}

type mfaPickerTransition struct {
	screen browserScreen
	stack  []browserScreen
}

type Browser struct {
	State         BrowserState
	PreviousState BrowserState

	CurrentPage                   *BloksBundle
	currentScreenName             string
	currentScreenTag              string
	currentScreenOnDismiss        func(context.Context) error
	currentScreenSheetID          uint64
	nextSheetID                   uint64
	currentScreenInitialLocalVars map[BloksVariableID]*BloksScriptLiteral
	screenStack                   []browserScreen
	mfaPickerTransition           *mfaPickerTransition
	setupAFADTimers               []*afadTimerState

	Config  *BrowserConfig
	Bridge  *InterpBridge
	profile browserPlatformProfile

	AFADNotification string
	AFADInterval     time.Duration
	AFADCallback     func(context.Context) error
	MFACanGoBack     bool

	AuthCodeEntryChosen bool

	LoginData    string
	DisplayedURL string

	PendingDialog       *BloksDialog
	DialogPreviousState BrowserState

	PasswordResetRequested bool
	SubmittedUsername      string
	SubmittedPassword      string

	LastError                l10n.Message
	PageTransitionCount      uint64
	ActionRPCCount           uint64
	pendingIncorrectPassword bool
}

func (b *Browser) currentScreen() browserScreen {
	return browserScreen{
		page:             b.CurrentPage,
		state:            b.State,
		name:             b.currentScreenName,
		tag:              b.currentScreenTag,
		afadInterval:     b.AFADInterval,
		afadCallback:     b.AFADCallback,
		onDismiss:        b.currentScreenOnDismiss,
		sheetID:          b.currentScreenSheetID,
		initialLocalVars: b.currentScreenInitialLocalVars,
	}
}

func (b *Browser) screenSheetID(caller *Interpreter) (uint64, bool) {
	if caller == nil {
		return b.currentScreenSheetID, b.CurrentPage != nil
	}
	if b.CurrentPage.GetInterpreter() == caller {
		return b.currentScreenSheetID, true
	}
	for i := len(b.screenStack) - 1; i >= 0; i-- {
		if b.screenStack[i].page.GetInterpreter() == caller {
			return b.screenStack[i].sheetID, true
		}
	}
	return 0, false
}

func (b *Browser) previousScreen() browserScreen {
	if len(b.screenStack) == 0 {
		return browserScreen{}
	}
	return b.screenStack[len(b.screenStack)-1]
}

func (b *Browser) resetMFAPickerLocalVars() {
	if b.State != StateChooseMFAPage || b.CurrentPage == nil || b.CurrentPage.Interpreter == nil || b.currentScreenInitialLocalVars == nil {
		return
	}
	// Meta's method_picker sets a local loading guard on Continue and relies on VisibilityExtension.on_appear to clear it when the screen reappears.
	b.CurrentPage.Interpreter.LocalVars = cloneBloksLiteralMap(b.currentScreenInitialLocalVars, 0)
}

func (b *Browser) setScreen(screen browserScreen) {
	b.CurrentPage = screen.page
	b.State = screen.state
	b.currentScreenName = screen.name
	b.currentScreenTag = screen.tag
	b.currentScreenOnDismiss = screen.onDismiss
	b.currentScreenSheetID = screen.sheetID
	b.currentScreenInitialLocalVars = screen.initialLocalVars
	b.AuthCodeEntryChosen = false
	b.AFADInterval = screen.afadInterval
	b.AFADCallback = screen.afadCallback
	b.resetMFAPickerLocalVars()
}

func (b *Browser) pushScreen(
	page *BloksBundle,
	state BrowserState,
	name, tag string,
	afadInterval time.Duration,
	afadCallback func(context.Context) error,
	onDismiss func(context.Context) error,
	sheetID uint64,
) {
	if b.CurrentPage != nil && b.State != StateInitialMessenger && b.State != StateUnknown &&
		!(b.State == StateInitialInstagram && state == StateEmailPasswordPage) {
		saved := b.currentScreen()
		if saved.state == StateAFADPageWaiting {
			saved.state = StateAFADPage
		}
		b.screenStack = append(b.screenStack, saved)
	}
	var initialLocalVars map[BloksVariableID]*BloksScriptLiteral
	if (state == StateChooseMFAPage || state == StateMFALandingPage) && page != nil && page.Interpreter != nil {
		initialLocalVars = cloneBloksLiteralMap(page.Interpreter.LocalVars, 0)
	}
	b.setScreen(browserScreen{
		page:             page,
		state:            state,
		name:             name,
		tag:              tag,
		afadInterval:     afadInterval,
		afadCallback:     afadCallback,
		onDismiss:        onDismiss,
		sheetID:          sheetID,
		initialLocalVars: initialLocalVars,
	})
	b.PageTransitionCount++
}

func (b *Browser) popScreen(stateOverride BrowserState) {
	if len(b.screenStack) == 0 {
		return
	}
	last := len(b.screenStack) - 1
	prev := b.screenStack[last]
	b.screenStack[last] = browserScreen{}
	b.screenStack = b.screenStack[:last]
	if stateOverride != StateUnknown {
		prev.state = stateOverride
	}
	b.setScreen(prev)
}

func (b *Browser) openScreen(
	ctx context.Context,
	name, tag string,
	page *BloksBundle,
	props map[string]*BloksScriptLiteral,
	onDismiss func(context.Context) error,
	cds bool,
	caller *Interpreter,
) (retErr error) {
	log := zerolog.Ctx(ctx)
	log.Debug().Str("state", string(b.State)).Str("screen", name).Msg("Displaying new screen from Bloks")
	pickerTransition := b.mfaPickerTransition
	b.mfaPickerTransition = nil
	fromMFAPicker := b.State == StateChooseMFAPage || pickerTransition != nil
	prevTransitions := b.PageTransitionCount
	defer func() {
		if retErr != nil && pickerTransition != nil && b.PageTransitionCount == prevTransitions {
			b.restoreMFAPicker(pickerTransition)
		}
	}()
	newState := StateUnknown
	switch name {
	case "com.bloks.www.caa.login.login_homepage":
		newState = StateEmailPasswordPage
	case "com.bloks.www.caa.login.landing_screen":
		newState = StateLandingPage
	case "com.bloks.www.caa.ar.authentication_confirmation":
		newState = authenticationConfirmationPageState(page)
	case "com.bloks.www.caa.ar.select_account",
		"com.bloks.www.caa.login.aymh_multiple_profiles_screen_entry":
		newState = StateAccountSelectionPage
	case "com.bloks.www.caa.login.aymh_single_profile_screen_entry":
		newState = StateAuthenticationConfirm
	case "com.bloks.www.caa.ar.code_entry":
		newState = b.profile.caaCodeEntryState
	case "com.bloks.www.ap.two_step_verification.code_entry":
		newState = StateCodeEntryPage
	case "com.bloks.www.two_step_verification.entrypoint":
		newState = b.profile.twoStepEntrypointState(page)
		b.profile.logTwoStepEntrypoint(log, page, newState)
		b.MFACanGoBack = hasTryAnotherWay(page)
		switch newState {
		case StateTOTPPage, StateBackupCodePage, StateWhatsAppPage, StateSMSPage, StateCodeEntryPage:
			if b.MFACanGoBack && !fromMFAPicker {
				newState = StateMFALandingPage
			}
		}
	case "com.bloks.www.two_step_verification.enter_text_captcha_code",
		"com.bloks.www.caa.ar.sms_captcha",
		"com.bloks.www.ap.anti_scripting.text_captcha":
		newState = StateCaptchaPage
	case "com.bloks.www.ap.two_step_verification.approve_from_another_device",
		"com.bloks.www.two_step_verification.approve_from_another_device":
		// Meta tends to send you here by default and we need to treat it as
		// a landing page that we then navigate to the MFA method picker
		// from. But in case we already went to the method picker and picked
		// AFAD, then we will end up back here and we want to actually do
		// AFAD, not redirect back to the picker again.
		if fromMFAPicker {
			newState = StateAFADPage
		} else {
			newState = StateMFALandingPage
		}
	case "com.bloks.www.ap.two_step_verification.limbo_proactive":
		newState = StateAFADPage
	case "com.bloks.www.ap.two_step_verification.challenge_picker",
		"com.bloks.www.two_step_verification.method_picker",
		"com.bloks.www.caa.ar.initiate_view":
		newState = StateChooseMFAPage
	case "com.bloks.www.caa.ar.auth_method":
		newState = b.profile.authMethodState
	case "com.bloks.www.ap.two_step_verification.google_oauth":
		if fromMFAPicker {
			return b.rejectMFALandingFromPicker(pickerTransition, b.profile.errors.MandatoryOAuth)
		}
		if !hasTryAnotherWay(page) && !b.profile.hasMFAMethodsOnLanding(page) {
			return b.profile.errors.MandatoryOAuth
		}
		newState = StateMFALandingPage
	case "com.bloks.www.two_factor_login.enter_totp_code",
		"com.bloks.www.two_step_verification.enter_totp_code",
		"com.bloks.www.ap.two_step_verification.enter_totp_code":
		newState = StateTOTPPage
	case "com.bloks.www.ap.two_step_verification.login_with_third_party":
		newState = StateOAuthPage
	case "com.bloks.www.two_step_verification.enter_sms_code":
		newState = StateSMSPage
	case "com.bloks.www.two_factor_login.enter_backup_code",
		"com.bloks.www.two_step_verification.enter_backup_code",
		"com.bloks.www.ap.two_step_verification.enter_backup_code":
		newState = StateBackupCodePage
	case "com.bloks.www.ap.two_step_verification.contactpoint_chooser",
		"com.bloks.www.two_step_verification.contactpoint_chooser":
		newState = StateChooseContactPointPage
	case "com.bloks.www.approve_from_another_device.xmds.challenged_device_denied":
		return loginerrors.AFADStopped
	case "com.bloks.www.two_step_verification.enter_whatsapp_code":
		newState = StateWhatsAppPage
	case "com.bloks.www.ap.passkey_auth":
		newState = StatePasskeyPage
	case "com.bloks.www.two_step_verification.no_op_captcha":
		newState = StateSilentCaptchaPage
	case "com.bloks.www.two_step_verification.google_recaptcha",
		"com.bloks.www.ap.anti_scripting.recaptcha":
		newState = StateReCaptchaPage
	case "com.bloks.www.caa.login.password_as_id_confirmation":
		newState = StateSuggestedAccountPage
	case "com.bloks.www.caa.assistive_login_confirmation":
		if page.FindDescendant(FilterByAttribute("bk.data.TextSpan", "text", "Continue")).FindContainingButton() == nil {
			return fmt.Errorf("unexpected new screen %s", name)
		}
		newState = StateSuggestedAccountPage
	case "com.bloks.www.caa.ar.password_form",
		"com.bloks.www.caa.login.aymh_password_entry":
		newState = StatePasswordFormPage
	case "com.bloks.www.caa.ar.auto_conf_opt_in":
		newState = StateAutoConfOptIn
	default:
		return fmt.Errorf("unexpected new screen %s", name)
	}
	if newState == StateUnknown {
		return fmt.Errorf("can't handle new screen %s in state %s", name, b.State)
	}

	setupTimer := &afadTimerState{}
	b.setupAFADTimers = append(b.setupAFADTimers, setupTimer)
	parent := caller
	if parent == nil {
		parent = b.CurrentPage.GetInterpreter()
	}
	err := page.setupInterpreterWithProps(ctx, b.Bridge, parent, true, props)
	last := len(b.setupAFADTimers) - 1
	b.setupAFADTimers[last] = nil
	b.setupAFADTimers = b.setupAFADTimers[:last]
	if err != nil {
		return err
	}

	incorrectPassword := newState == StateChooseMFAPage &&
		(hasVisibleIncorrectPasswordText(ctx, page) ||
			(b.State == StateMFALandingPage && hasVisibleIncorrectPasswordText(ctx, b.CurrentPage)))

	var sheetID uint64
	if cds {
		b.nextSheetID++
		sheetID = b.nextSheetID
	} else {
		var found bool
		sheetID, found = b.screenSheetID(caller)
		if !found {
			sheetID = b.currentScreenSheetID
		}
	}
	b.pushScreen(page, newState, name, tag, setupTimer.interval, setupTimer.callback, onDismiss, sheetID)
	b.pendingIncorrectPassword = incorrectPassword
	return nil
}

func findAutoConfDeclineButton(page *BloksBundle) *BloksTreeComponent {
	if page == nil {
		return nil
	}
	for _, span := range page.FindDescendants(FilterByComponent("bk.data.TextSpan")) {
		switch strings.ToLower(strings.TrimSpace(span.GetAttribute("text"))) {
		case "not now", "skip", "no thanks", "cancel", "decline":
			if btn := span.FindContainingButton(); btn != nil {
				return btn
			}
		}
	}
	for _, ext := range page.FindDescendants(FilterByComponent("bk.components.AccessibilityExtension", "accessibilityExtension")) {
		if role := ext.GetAttribute("role"); role != "" && !strings.EqualFold(role, "button") {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(ext.GetAttribute("label"))) {
		case "close", "dismiss", "back":
			if btn := ext.FindContainingButton(); btn != nil {
				return btn
			}
		}
	}
	return nil
}

func (b *Browser) saveMFAPickerTransition() {
	if b.State == StateChooseMFAPage && b.mfaPickerTransition == nil {
		b.mfaPickerTransition = &mfaPickerTransition{
			screen: b.currentScreen(),
			stack:  slices.Clone(b.screenStack),
		}
	}
}

func (b *Browser) restoreMFAPicker(pickerTransition *mfaPickerTransition) {
	if pickerTransition != nil {
		b.screenStack = slices.Clone(pickerTransition.stack)
		b.setScreen(pickerTransition.screen)
	}
}

func (b *Browser) rejectMFALandingFromPicker(pickerTransition *mfaPickerTransition, singleMethodErr error) error {
	b.restoreMFAPicker(pickerTransition)
	b.resetMFAPickerLocalVars()
	if !b.MFACanGoBack {
		return singleMethodErr
	}
	b.LastError = msgErrMFAMethodRejected.Render(l10n.Params{"service": b.profile.serviceName})
	return nil
}

func (b *Browser) finishMFAPickerTransition() error {
	pickerTransition := b.mfaPickerTransition
	b.mfaPickerTransition = nil
	if pickerTransition == nil || b.State != StateMFALandingPage {
		return nil
	}
	err := b.profile.errors.NoSupportedMFA
	if b.currentScreenName == "com.bloks.www.ap.two_step_verification.google_oauth" {
		err = b.profile.errors.MandatoryOAuth
	}
	return b.rejectMFALandingFromPicker(pickerTransition, err)
}

func (b *Browser) resolveRestoredLandingState(target browserScreen, leftMFAPicker bool) BrowserState {
	if target.state != StateMFALandingPage {
		return target.state
	}
	switch target.name {
	case "com.bloks.www.ap.two_step_verification.approve_from_another_device",
		"com.bloks.www.two_step_verification.approve_from_another_device":
		if leftMFAPicker {
			return StateAFADPage
		}
		return StateMFALandingPage
	case "com.bloks.www.ap.two_step_verification.google_oauth":
		if b.profile.hasMFAMethodsOnLanding(target.page) {
			return StateChooseMFAPage
		}
		return StateMFALandingPage
	default:
		if resolved := b.profile.twoStepEntrypointState(target.page); resolved != StateMFALandingPage {
			return resolved
		}
		if leftMFAPicker && findAFADNotification(target.page) != nil {
			return StateAFADPage
		}
		return StateMFALandingPage
	}
}

func (b *Browser) passwordResetRequiredError() error {
	if !b.PasswordResetRequested || b.State == StateSuccess {
		return nil
	}
	return loginerrors.PasswordResetRequired(b.profile.serviceName)
}

func (b *Browser) uninformativeLoginError(callsite string) bridgev2.RespError {
	return loginerrors.Uninformative(b.profile.uninformativeMessage, callsite)
}

var instagramLoginSafeDiagnosticPattern = regexp.MustCompile(
	`(?i)(unimplemented function|unexpected new screen|can't handle new screen)\s+([a-z0-9_.-]+)`,
)

func isInvalidCredentialsError(err error) bool {
	message := err.Error()
	return strings.Contains(message, "Invalid username or password") ||
		strings.Contains(message, "The password you entered is incorrect")
}

func isComponentHidden(ctx context.Context, interp *Interpreter, comp *BloksTreeComponent) bool {
	if comp.Attributes["visibility"] != nil {
		return comp.GetAttribute("visibility") != "visible"
	}
	bind := comp.Attributes["on_bind"]
	if bind == nil {
		return false
	}
	scripts, ok := bind.BloksTreeNodeContent.(*BloksTreeScriptSet)
	if !ok {
		return false
	}
	script, ok := scripts.Scripts["visibility"]
	if !ok {
		return false
	}
	if interp == nil {
		return true
	}
	vis, err := evalAs[string](ctx, interp, &script.AST, "on_bind.visibility")
	return err != nil || vis != "visible"
}

func hasVisibleIncorrectPasswordText(ctx context.Context, page *BloksBundle) bool {
	if page == nil {
		return false
	}
	return page.FindDescendant(func(comp *BloksTreeComponent) bool {
		if comp.ComponentID != "bk.data.TextSpan" || !strings.Contains(comp.GetAttribute("text"), "The password you entered is incorrect") {
			return false
		}
		return comp.FindAncestor(func(anc *BloksTreeComponent) bool {
			return isComponentHidden(ctx, page.Interpreter, anc)
		}) == nil
	}) != nil
}

func cloneBloksLiteral(lit *BloksScriptLiteral, depth int) *BloksScriptLiteral {
	if lit == nil || depth > 16 {
		return lit
	}
	switch val := lit.Value().(type) {
	case map[string]*BloksScriptLiteral:
		return BloksLiteralOf(cloneBloksLiteralMap(val, depth+1))
	case []*BloksScriptLiteral:
		cloned := make([]*BloksScriptLiteral, len(val))
		for i, item := range val {
			cloned[i] = cloneBloksLiteral(item, depth+1)
		}
		return BloksLiteralOf(cloned)
	default:
		return lit
	}
}

func cloneBloksLiteralMap[K ~string](src map[K]*BloksScriptLiteral, depth int) map[K]*BloksScriptLiteral {
	if src == nil {
		return nil
	}
	dst := make(map[K]*BloksScriptLiteral, len(src))
	for k, v := range src {
		dst[k] = cloneBloksLiteral(v, depth)
	}
	return dst
}

func IsUnsupportedFlowError(err error) bool {
	if err == nil {
		return false
	}
	message := err.Error()
	return instagramLoginSafeDiagnosticPattern.MatchString(message) ||
		strings.Contains(message, "(unimplemented_function ") ||
		strings.Contains(message, "(unexpected_screen ")
}

func IsRateLimitError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "We limit how often you can")
}

func instagramLoginSubmissionErrorDiagnostic(err error) (kind, detail string) {
	if err == nil {
		return "none", ""
	}
	var checkpointErr CheckpointError
	if errors.As(err, &checkpointErr) {
		return "server_rejection", ""
	}
	message := err.Error()
	switch {
	case isInvalidCredentialsError(err):
		return "invalid_credentials", ""
	case strings.Contains(message, "isn’t connected to an account") ||
		strings.Contains(message, "isn't connected to an account"):
		return "unlinked_identifier", ""
	case strings.Contains(message, "com.bloks.www.caa.assistive_login_confirmation"):
		return "invalid_identifier", ""
	case strings.Contains(message, "unexpected HTTP status 429"):
		return "rate_limited", ""
	}
	match := instagramLoginSafeDiagnosticPattern.FindStringSubmatch(message)
	if len(match) == 3 {
		switch strings.ToLower(match[1]) {
		case "unimplemented function":
			return "unimplemented_function", match[2]
		case "unexpected new screen", "can't handle new screen":
			return "unexpected_screen", match[2]
		}
	}
	return "other", ""
}

func CredentialsStep(platform types.Platform) *bridgev2.LoginStep {
	b := Browser{profile: browserProfile(platform)}
	return b.credentialsStep()
}

func (b *Browser) credentialsStep() *bridgev2.LoginStep {
	return &bridgev2.LoginStep{
		Type:         bridgev2.LoginStepTypeUserInput,
		StepID:       b.stepID("email_password"),
		Instructions: b.stepInstructions("", b.profile.credentialsInstruction),
		UserInputParams: &bridgev2.LoginUserInputParams{
			Fields: []bridgev2.LoginInputDataField{
				{ID: "username", Name: msgFieldUsernameName.Message(), Type: bridgev2.LoginInputFieldTypeUsername, AutofillDomain: b.profile.autofillDomain},
				{ID: "password", Name: msgFieldPasswordName.Message(), Type: bridgev2.LoginInputFieldTypePassword, AutofillDomain: b.profile.autofillDomain},
			},
		},
	}
}

func (b *Browser) stepID(name string) string {
	return b.profile.stepIDPrefix + "." + name
}

func (b *Browser) notConnectedMessage(username string) l10n.Message {
	if strings.Contains(username, "@") {
		return msgErrEmailNotConnected.Render(l10n.Params{"service": b.profile.serviceName})
	}
	return msgErrUsernameNotConnected.Render(l10n.Params{"service": b.profile.serviceName})
}

func (b *Browser) rejectedCodeMessage() l10n.Message {
	return msgErrCodeRejected.Render(l10n.Params{"service": b.profile.serviceName})
}

func (b *Browser) codeNotSentMessage() l10n.Message {
	return msgErrCodeNotSent.Render(l10n.Params{"service": b.profile.serviceName})
}

type scriptInventory struct {
	variables map[BloksVariableID]struct{}
}

func newScriptInventory() *scriptInventory {
	return &scriptInventory{
		variables: map[BloksVariableID]struct{}{},
	}
}

func (inv *scriptInventory) add(node *BloksScriptNode, interp *Interpreter, visited map[BloksScriptID]struct{}) {
	if node == nil {
		return
	}
	call, ok := node.Content.(*BloksScriptFuncall)
	if !ok {
		return
	}
	switch call.Function {
	case "bk.action.bloks.GetVariable2", "bk.action.bloks.GetVariableWithScope",
		"bk.action.bloks.WriteLocalState", "bk.action.bloks.WriteGlobalConsistencyStore":
		if name, ok := literalStringArg(call, 0); ok {
			inv.variables[BloksVariableID(name)] = struct{}{}
		}
	case "bk.action.bloks.GetScript":
		if name, ok := literalStringArg(call, 0); ok && interp != nil {
			id := BloksScriptID(name)
			if _, seen := visited[id]; !seen {
				visited[id] = struct{}{}
				if script := interp.Scripts[id]; script != nil {
					inv.add(script.Body, interp, visited)
				}
			}
		}
	}
	for idx := range call.Args {
		inv.add(&call.Args[idx], interp, visited)
	}
}

func literalStringArg(call *BloksScriptFuncall, idx int) (string, bool) {
	if len(call.Args) <= idx {
		return "", false
	}
	literal, ok := call.Args[idx].Content.(*BloksScriptLiteral)
	if !ok {
		return "", false
	}
	value, ok := literal.Value().(string)
	return value, ok
}

func buttonScriptInventory(button *BloksTreeComponent, interp *Interpreter) *scriptInventory {
	inv := newScriptInventory()
	for _, name := range []BloksAttributeID{"on_click", "on_touch_down", "on_touch_up"} {
		if script := button.GetScript(name); script != nil {
			inv.add(&script.AST, interp, map[BloksScriptID]struct{}{})
		}
	}
	return inv
}

func resetPendingCodeSubmissionFlags(button *BloksTreeComponent, interp *Interpreter) int {
	if button == nil || interp == nil {
		return 0
	}
	reset := 0
	for id := range buttonScriptInventory(button, interp).variables {
		if !strings.Contains(strings.ToLower(string(id)), "pending") {
			continue
		}
		if _, ok := interp.LocalVars[id]; ok {
			interp.LocalVars[id] = BloksLiteralOf(false)
			reset++
		}
		if _, ok := interp.GlobalVars[id]; ok {
			interp.GlobalVars[id] = BloksLiteralOf(false)
			reset++
		}
	}
	return reset
}

func clearTrueFlags(interp *Interpreter, names map[BloksVariableID]struct{}) int {
	cleared := 0
	for _, vars := range []map[BloksVariableID]*BloksScriptLiteral{interp.LocalVars, interp.GlobalVars} {
		for id, value := range vars {
			if names != nil {
				if _, ok := names[id]; !ok {
					continue
				}
			}
			if value == nil {
				continue
			}
			if flag, ok := value.Value().(bool); ok && flag {
				vars[id] = BloksLiteralOf(false)
				cleared++
			}
		}
	}
	return cleared
}

func copyVariables(vars map[BloksVariableID]*BloksScriptLiteral) map[BloksVariableID]*BloksScriptLiteral {
	return maps.Clone(vars)
}

var genericDeviceNetworkInfo = map[string]any{
	"active_subscriptions_info": nil,
	"default_subscription_info": map[string]any{
		"network_type":           18,
		"is_data_roaming":        1,
		"is_esim":                nil,
		"is_gsm_roaming":         0,
		"is_sim_sms_capable":     nil,
		"is_mobile_data_enabled": 0,
		"sim_carrier_id":         2578,
		"sim_carrier_id_name":    "Tello",
		"sim_state":              5,
		"sim_operator":           "310240",
		"sim_operator_name":      "Tello",
		"signal_strength":        2,
		"group_id_level_1":       nil,
		"network_operator":       "310260",
	},
	"is_airplane_mode":           0,
	"is_active_network_cellular": 0,
	"is_device_sms_capable":      1,
	"sim_count":                  2,
	"is_wifi":                    1,
}

func (b *Browser) initialLoginParams() (BloksParamsInner, error) {
	params := BloksParamsInner{
		"account_list":           []any{},
		"blocked_uid":            []any{},
		"device_id":              b.Bridge.DeviceID,
		"disable_auto_login":     false,
		"family_device_id":       b.Bridge.FamilyDeviceID,
		"show_internal_settings": false,
		"waterfall_id":           hex.EncodeToString(random.Bytes(16)),
	}
	switch b.Config.Platform {
	case types.MessengerLiteIOS:
		params["auto_login_interstitial_experiment_group"] = ""
		params["disable_recursive_auto_login_interstitial"] = true
		params["is_from_logged_in_switcher"] = false
		params["layered_homepage_experiment_group"] = "not_in_experiment"
		params["machine_id"] = b.Bridge.MachineID
		params["offline_experiment_group"] = "caa_iteration_v2_perf_ls_ios_test_1"
		params["use_auto_login_interstitial"] = true
	case types.MessengerLiteAndroid:
		params["INTERNAL_INFRA_THEME"] = "THREE_NEUTRAL_GRAY"
		params["device_emails"] = []any{}
		params["offline_experiment_group"] = "caa_iteration_v3_perf_msg_6"
		params["openid_tokens"] = map[string]any{}
		params["spectra_guardian_token"] = ""
	default:
		return nil, fmt.Errorf("no initial bloks params for platform %s", b.Config.Platform.String())
	}
	return params, nil
}

func (b *Browser) instagramDirectLoginParams() BloksParamsInner {
	return BloksParamsInner{
		"device_id":                  b.Bridge.AndroidDeviceID,
		"disable_auto_login":         false,
		"family_device_id":           b.Bridge.FamilyDeviceID,
		"is_caa_perf_enabled":        true,
		"is_from_logged_in_switcher": false,
		"is_from_logged_out":         true,
		"last_auto_login_time":       int64(0),
		"logged_out_user":            "",
		"logout_source":              "",
		"offline_experiment_group":   "caa_iteration_v3_perf_ig_4",
		"qe_device_id":               b.Bridge.DeviceID,
		"qpl_join_id":                nil,
		"show_internal_settings":     false,
		"waterfall_id":               uuid.NewString(),
	}
}

// You will want an explanation of how to maintain this code.
//
// The problem being solved is tricky because Facebook wants to shake their frontend around like a
// dog with a stick, and you never really know which way things will get yanked. State changes
// happen in all kinds of callbacks. But at the same time we kind of need to keep track of where we
// are at least a bit, so we know what page we're on and whether there was an error we need to
// report to the user. Despite not being able to write down the whole flow graph explicitly.
//
// The current implementation of the page state graph works as follows.
//
// There is a single b.State variable that keeps track of what page we're on. This is associated
// with a single Bloks bundle stored in b.CurrentPage. Only one page can be displayed/active at a
// time. Now note that there are also Bloks bundles that represent actions. But these aren't
// incorporated into the state graph, unlike in previous versions of this code. Instead, when we get
// an action bundle, we execute it immediately, and just catch up later to see if it did what we
// were hoping it would.
//
// The state starts off in the platform-specific initial state, which kicks things off by making a Bloks request manually
// and executing the action that it gets back. When an action is executed, it can trigger further
// action RPC calls, which can execute further actions. Or it can trigger page RPC calls, which lead
// to the interpreter invoking DisplayNewScreen, which updates the page state.
//
// Now, depending on the page state, we have a big switch statement that tells us what actions to
// undertake. This maps reasonably to the human interpretation of "which page am I looking at, and
// therefore what buttons should I try to tap". We expect that executing the logic for a given page
// will do some sequence of actions that navigates us to another page, and if it doesn't, we crash.
// The tricky part comes in when we want to incorporate user input and recoverable errors into that
// flow.
//
// User input: Our implementation here is driven in part by how bridgev2 handles user input. Which
// is that you return a list of input fields, then get called back later with the values for those
// input fields, and must then return another list of input fields, and so on until eventually you
// return success. To provide that interface on top of our big switch statement, we put the switch
// statement in a loop, and give each switch case the capability to return user input fields. Then
// the loop keeps running the switch statement to transition through pages until reaching one where
// the implementation says "this page needs some inputs to complete". Bridgev2 calls us back later
// with the values for those inputs, and the same switch case sees that it has now been passed
// values, so it skips over returning the user input list, and instead uses those values to complete
// the page logic.
//
// Recoverable errors: This is handled by a single b.LastError variable, which is intended
// exclusively for recoverable errors that occur within a single page (i.e., an error that occurs by
// redirecting to a separate error page would not be handled by this mechanism). We have at least
// two different ways we can get a recoverable error, which Facebook chooses between based on
// planetary alignment and the phase of the moon.
//
// One is that executing the page interactions can trigger a Bloks error popup, which the
// interpreter translates into returning a Golang error object. In cases where this might happen due
// to bad user input, we check the error return value, see if it's an error message from Facebook
// that we understand, and if so, assign it to b.LastError. (Otherwise we just return it as fatal.)
//
// The second case is that executing the page interactions doesn't throw an error, but does update a
// page variable, which is intended to display the error message inline. Rather than try to parse
// out those inline error messages from the actual page contents, which is tricky given Facebook's
// disgusting lack of proper CSS selector or other navigability/accessibility features, we just use
// the interpreter to hook onto those variables, and update b.LastError when one of them gets set.
//
// In summary, we execute the page logic, maybe catch certain errors, and at the end of it, either
// we are on a new page (in which case b.LastError is reset), or we are still on the same page and
// b.LastError is set to something (in which case we loop back, display the error to the user, and
// ask for input again), or we are still on the same page and there is no b.LastError (in which case
// there has been a logic error and we crash).
//
// To make the above happen as described, we follow this pattern for all switch cases that take user
// input:
//
// ```
// case StateAskingForXYZPage:
//   xyz := userInput["xyz"]
//   if xyz == "" {
//     step = &bridgev2.LoginStep{ ... }
//     break
//   }
//
//   delete(userInput, "xyz")
//   b.LastError = "Some generic message about how XYZ was rejected"
//
//   ... try to submit xyz, maybe overwrite b.LastError ...
// ```
//
// If the submission logic works, and we end up on a new page, b.LastError is thrown away. If it
// doesn't work, we have a placeholder error message that can be shown to the user next time.
// (Include it into the instructions in the returned LoginStep if it's set.) If our variable watches
// or error checking work properly, we will get a more specific b.LastError that can be used
// instead. And finally, note that deleting the field from userInput ensures that if we end up in an
// error state, then we'll re-prompt the user for input, rather than reusing what they gave last
// time.

func NewBrowser(cfg *BrowserConfig) (*Browser, error) {
	profile := browserProfile(cfg.Platform)
	b := Browser{
		State:   profile.initialState,
		Config:  cfg,
		profile: profile,
	}
	attestationKey := cfg.AttestationKey
	if attestationKey == nil {
		var err error
		attestationKey, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, fmt.Errorf("generate attestation key: %w", err)
		}
	}
	attestationPublicKey, err := x509.MarshalPKIXPublicKey(&attestationKey.PublicKey)
	if err != nil {
		return nil, fmt.Errorf("get attestation public key: %w", err)
	}
	attestationKeyHash := sha256.Sum256(attestationPublicKey)
	b.Bridge = &InterpBridge{
		DeviceID:       FormatDeviceID(cfg.Platform, uuid.New()),
		FamilyDeviceID: FormatDeviceID(cfg.Platform, uuid.New()),
		// Note: machine_id is set to an empty string the first time the user ever logs in
		// to any account on a given physical device. After a successful login, the login
		// response payload contains a new machine_id that is stored in shady locations that
		// the user can never normally clear even after uninstalling all their apps, and
		// used for all subsequent login attempts to enable persistent tracking across
		// multiple accounts on the same physical device.
		//
		// We do not replicate the second part of that behavior. However, doing so means
		// phone number login does not work, as phone number logins are rejected without a
		// valid machine_id. Note that this implies that the official app is unable to do
		// phone number login, either, unless you've previously logged in a different way
		// (to any account) on the same device. Yes, I tested that.
		//
		// The machine_id would generally be a 24 character alphanumeric string. However it
		// cannot be generated on the client side so this fact is purely informational.
		MachineID:         "",
		DeviceNetworkInfo: genericDeviceNetworkInfo,
		EncryptPassword:   cfg.EncryptPassword,
		SignRequestData: func(ctx context.Context, data any) (any, error) {
			payload, ok := data.(string)
			if !ok {
				payloadBytes, err := json.Marshal(data)
				if err != nil {
					return nil, fmt.Errorf("marshal request data: %w", err)
				}
				payload = string(payloadBytes)
			}
			hash := sha256.Sum256([]byte(payload))
			sig, err := ecdsa.SignASN1(rand.Reader, attestationKey, hash[:])
			if err != nil {
				return nil, fmt.Errorf("sign request data: %w", err)
			}
			return map[string]any{
				"keyHash":   hex.EncodeToString(attestationKeyHash[:]),
				"data":      base64.StdEncoding.EncodeToString([]byte(payload)),
				"signature": base64.StdEncoding.EncodeToString(sig),
			}, nil
		},
		DoPageRPC: func(ctx context.Context, name string, params map[string]string) (*BloksBundle, error) {
			log := zerolog.Ctx(ctx)
			log.Debug().Str("state", string(b.State)).Str("rpc", name).Str("rpc_type", "page").Msg("Invoking RPC from Bloks")
			paramsInner := BloksParamsInner{}
			if rawParams := params["params"]; rawParams != "" {
				err := json.Unmarshal([]byte(rawParams), &paramsInner)
				if err != nil {
					return nil, fmt.Errorf("parsing %s params: %w", name, err)
				}
			}
			appDoc, err := GetBloksAppDoc(cfg.Platform)
			if err != nil {
				return nil, fmt.Errorf("rpc %s: %w", name, err)
			}
			bundle, err := cfg.MakeBloksRequest(ctx, appDoc, name, paramsInner, b.Bridge.DeviceID, b.Bridge.FamilyDeviceID)
			if err != nil {
				return nil, fmt.Errorf("rpc %s: %w", name, err)
			}
			return bundle, nil
		},
		DoActionRPC: func(ctx context.Context, name string, params map[string]string, caller *Interpreter) (*BloksScriptNode, error) {
			b.ActionRPCCount++
			log := zerolog.Ctx(ctx)
			log.Debug().Str("state", string(b.State)).Str("rpc", name).Str("rpc_type", "action").Msg("Invoking RPC from Bloks")
			paramsInner := BloksParamsInner{}
			if rawParams := params["params"]; rawParams != "" {
				err := json.Unmarshal([]byte(rawParams), &paramsInner)
				if err != nil {
					return nil, fmt.Errorf("parsing %s params: %w", name, err)
				}
			}
			actionDoc, err := GetBloksActionDoc(cfg.Platform)
			if err != nil {
				return nil, fmt.Errorf("rpc %s: %w", name, err)
			}
			bundle, err := cfg.MakeBloksRequest(ctx, actionDoc, name, paramsInner, b.Bridge.DeviceID, b.Bridge.FamilyDeviceID)
			if err != nil {
				return nil, fmt.Errorf("rpc %s: %w", name, err)
			}
			action := bundle.Action()
			if action == nil {
				// This is a super weird action that appears to be handled by the Bloks runtime in
				// an unusual way. It is basically an action, but formatted as a page with a
				// component inside it that has the action code, but then the page itself is tagged
				// as an action.
				script := bundle.FindDescendant(FilterByComponent("action")).GetScript("on_load")
				if script == nil {
					return nil, fmt.Errorf("AP action from rpc %s did not contain script", name)
				}
				action = &script.AST
			}
			// Action payload doesn't include a new page, but it might include some
			// extra payloads or scripts, we need to merge those in.
			//
			// NB: Terrible bug happens if you re-assign b.CurrentPage.Interpreter here,
			// because the calling code still has a reference to the old interpreter and
			// any variable updates in the callback will be lost.
			target := caller
			if target == nil {
				target = b.CurrentPage.GetInterpreter()
			}
			if target != nil {
				err = target.MergeActionBundle(ctx, bundle)
				if err != nil {
					return nil, fmt.Errorf("merging interpreter with new action: %w", err)
				}
			}
			return action, nil
		},
		DisplayNewScreen: func(ctx context.Context, name, tag string, page *BloksBundle, caller *Interpreter) error {
			return b.openScreen(ctx, name, tag, page, nil, nil, false, caller)
		},
		OpenScreen: func(ctx context.Context, name, tag string, page *BloksBundle, props map[string]*BloksScriptLiteral, onDismiss func(context.Context) error, caller *Interpreter) error {
			return b.openScreen(ctx, name, tag, page, props, onDismiss, true, caller)
		},
		CloseScreen: func(ctx context.Context, caller *Interpreter, onComplete func(context.Context) error) error {
			if b.State == StateDialog || b.State == StateSuccess {
				return nil
			}
			targetSheetID, found := b.screenSheetID(caller)
			if !found {
				return nil
			}
			if ctx.Value(interpCtxOrigin) == nil {
				origin := caller
				if origin == nil {
					origin = b.CurrentPage.GetInterpreter()
				}
				if origin != nil {
					ctx = context.WithValue(ctx, interpCtxOrigin, origin)
				}
			}
			var dismissCallbacks []func(context.Context) error
			if targetSheetID == 0 {
				if caller != nil && b.CurrentPage.GetInterpreter() != caller {
					return nil
				}
				if len(b.screenStack) > 0 {
					prev := b.previousScreen()
					if prev.page == nil || prev.state == StateUnknown {
						return nil
					}
					if b.currentScreenOnDismiss != nil {
						dismissCallbacks = append(dismissCallbacks, b.currentScreenOnDismiss)
						b.currentScreenOnDismiss = nil
					}
					leftMFAPicker := b.State == StateChooseMFAPage || b.mfaPickerTransition != nil
					b.saveMFAPickerTransition()
					prev.state = b.resolveRestoredLandingState(prev, leftMFAPicker)
					zerolog.Ctx(ctx).Debug().
						Str("state", string(b.State)).
						Str("new_state", string(prev.state)).
						Msg("Closing native Bloks screen")
					b.popScreen(prev.state)
					b.pendingIncorrectPassword = false
				} else if b.currentScreenOnDismiss != nil {
					dismissCallbacks = append(dismissCallbacks, b.currentScreenOnDismiss)
					b.currentScreenOnDismiss = nil
				}
			} else if b.currentScreenSheetID == targetSheetID {
				keepIdx := -1
				for i := len(b.screenStack) - 1; i >= 0; i-- {
					if b.screenStack[i].sheetID != targetSheetID {
						keepIdx = i
						break
					}
				}
				if keepIdx >= 0 {
					prev := b.screenStack[keepIdx]
					if prev.page == nil || prev.state == StateUnknown {
						return nil
					}
					if b.currentScreenOnDismiss != nil {
						dismissCallbacks = append(dismissCallbacks, b.currentScreenOnDismiss)
						b.currentScreenOnDismiss = nil
					}
					leftMFAPicker := b.State == StateChooseMFAPage || b.mfaPickerTransition != nil
					for i := len(b.screenStack) - 1; i >= 0; i-- {
						if b.screenStack[i].sheetID == targetSheetID {
							if b.screenStack[i].state == StateChooseMFAPage {
								leftMFAPicker = true
							}
							if b.screenStack[i].onDismiss != nil {
								dismissCallbacks = append(dismissCallbacks, b.screenStack[i].onDismiss)
								b.screenStack[i].onDismiss = nil
							}
						}
					}
					b.saveMFAPickerTransition()
					b.screenStack = slices.DeleteFunc(b.screenStack, func(s browserScreen) bool {
						return s.sheetID == targetSheetID
					})
					prev.state = b.resolveRestoredLandingState(prev, leftMFAPicker)
					zerolog.Ctx(ctx).Debug().
						Str("state", string(b.State)).
						Str("new_state", string(prev.state)).
						Msg("Closing native Bloks screen")
					b.popScreen(prev.state)
					b.pendingIncorrectPassword = false
				} else {
					if b.currentScreenOnDismiss != nil {
						dismissCallbacks = append(dismissCallbacks, b.currentScreenOnDismiss)
						b.currentScreenOnDismiss = nil
					}
					for i := len(b.screenStack) - 1; i >= 0; i-- {
						if b.screenStack[i].sheetID == targetSheetID && b.screenStack[i].onDismiss != nil {
							dismissCallbacks = append(dismissCallbacks, b.screenStack[i].onDismiss)
							b.screenStack[i].onDismiss = nil
						}
					}
				}
			} else {
				var closedState BrowserState
				for i := len(b.screenStack) - 1; i >= 0; i-- {
					if b.screenStack[i].sheetID == targetSheetID {
						if closedState == StateUnknown {
							closedState = b.screenStack[i].state
						}
						if b.screenStack[i].onDismiss != nil {
							dismissCallbacks = append(dismissCallbacks, b.screenStack[i].onDismiss)
						}
					}
				}
				if closedState == StateUnknown && len(dismissCallbacks) == 0 {
					return nil
				}
				b.screenStack = slices.DeleteFunc(b.screenStack, func(s browserScreen) bool {
					return s.sheetID == targetSheetID
				})
				zerolog.Ctx(ctx).Debug().
					Str("state", string(b.State)).
					Str("closed_state", string(closedState)).
					Msg("Closing background native Bloks screen")
			}
			for _, cb := range dismissCallbacks {
				if b.State == StateSuccess || b.State == StateDialog {
					break
				}
				if err := cb(ctx); err != nil {
					return err
				}
			}
			if onComplete != nil && b.State != StateSuccess && b.State != StateDialog {
				return onComplete(ctx)
			}
			return nil
		},
		HandleLoginResponse: func(ctx context.Context, data string) error {
			log := zerolog.Ctx(ctx)
			log.Debug().Str("state", string(b.State)).Msg("Handling login response from Bloks")
			b.LoginData = data
			b.State = StateSuccess
			return nil
		},
		ShowLoggedInResetPassword: func(ctx context.Context) error {
			if !b.profile.isInstagram {
				return nil
			}
			zerolog.Ctx(ctx).Debug().
				Str("state", string(b.State)).
				Bool("login_already_handled", b.State == StateSuccess).
				Msg("Instagram requested the logged-in reset password screen")
			b.PasswordResetRequested = true
			return nil
		},
		StartTimer: func(name string, interval time.Duration, callback func(context.Context) error) error {
			switch name {
			case "approve_from_another_device_polling_timer":
				if n := len(b.setupAFADTimers); n > 0 {
					b.setupAFADTimers[n-1].interval = interval
					b.setupAFADTimers[n-1].callback = callback
				} else {
					b.AFADInterval = interval
					b.AFADCallback = callback
				}
			case "afad_auto_redirect_timer":
			case "notif_delivery_status_polling":
				if !b.profile.supportsNotificationTimer {
					return fmt.Errorf("unexpected timer %s", name)
				}
				// Instagram schedules this after sending a phone login
				// notification. It is delivery-status polling, not the
				// authentication continuation itself, so there is no work for
				// the bridge to schedule.
			default:
				return fmt.Errorf("unexpected timer %s", name)
			}
			return nil
		},
		CancelTimer: func(name string) error {
			switch name {
			case "wa_retriever":
			case "approve_from_another_device_polling_timer":
				if n := len(b.setupAFADTimers); n > 0 {
					b.setupAFADTimers[n-1].interval = 0
					b.setupAFADTimers[n-1].callback = nil
				} else {
					b.AFADInterval = 0
					b.AFADCallback = nil
					for i := range b.screenStack {
						b.screenStack[i].afadInterval = 0
						b.screenStack[i].afadCallback = nil
					}
				}
			case "afad_auto_redirect_timer":
			case "notif_delivery_status_polling":
				if !b.profile.supportsNotificationTimer {
					return fmt.Errorf("unexpected timer cancel %s", name)
				}
			default:
				return fmt.Errorf("unexpected timer cancel %s", name)
			}
			return nil
		},
		OpenURL: func(url string) error {
			b.DisplayedURL = url
			return nil
		},
		OpenDialog: func(ctx context.Context, dialog *BloksDialog) error {
			if dialog == nil {
				return fmt.Errorf("can't open a nil dialog")
			}
			if b.PendingDialog != nil {
				return fmt.Errorf("can't open a second dialog while one is pending")
			}
			zerolog.Ctx(ctx).Debug().
				Str("state", string(b.State)).
				Str("dialog_title", dialog.Title).
				Str("dialog_message", dialog.Message).
				Int("button_count", len(dialog.Buttons)).
				Msg("Displaying native Bloks dialog")
			b.DialogPreviousState = b.State
			b.PendingDialog = dialog
			b.State = StateDialog
			return nil
		},
		PopScreen: func(ctx context.Context, style string) error {
			if b.State == StateDialog || b.State == StateSuccess {
				return nil
			}
			prev := b.previousScreen()
			if prev.page == nil || prev.state == StateUnknown {
				return fmt.Errorf("can't pop screen without page history")
			}
			onDismiss := b.currentScreenOnDismiss
			b.currentScreenOnDismiss = nil
			leftMFAPicker := b.State == StateChooseMFAPage || b.mfaPickerTransition != nil
			b.saveMFAPickerTransition()
			prev.state = b.resolveRestoredLandingState(prev, leftMFAPicker)
			zerolog.Ctx(ctx).Debug().
				Str("state", string(b.State)).
				Str("style", style).
				Str("new_state", string(prev.state)).
				Msg("Popping native Bloks screen")
			b.popScreen(prev.state)
			b.pendingIncorrectPassword = false
			if onDismiss != nil {
				return onDismiss(ctx)
			}
			return nil
		},
		UnwindToScreen: func(ctx context.Context, tag string) error {
			if b.State == StateDialog || b.State == StateSuccess {
				return nil
			}
			if tag == "" {
				return fmt.Errorf("can't unwind to screen with empty tag")
			}
			if b.currentScreenTag == tag {
				b.resetMFAPickerLocalVars()
				return nil
			}
			idx := -1
			for i := len(b.screenStack) - 1; i >= 0; i-- {
				if b.screenStack[i].tag == tag {
					idx = i
					break
				}
			}
			if idx < 0 {
				return fmt.Errorf("can't unwind to screen %q that isn't in page history", tag)
			}
			var dismissCallbacks []func(context.Context) error
			if b.currentScreenOnDismiss != nil {
				dismissCallbacks = append(dismissCallbacks, b.currentScreenOnDismiss)
				b.currentScreenOnDismiss = nil
			}
			for i := len(b.screenStack) - 1; i > idx; i-- {
				if b.screenStack[i].onDismiss != nil {
					dismissCallbacks = append(dismissCallbacks, b.screenStack[i].onDismiss)
					b.screenStack[i].onDismiss = nil
				}
			}
			leftMFAPicker := b.State == StateChooseMFAPage || b.mfaPickerTransition != nil ||
				slices.ContainsFunc(b.screenStack[idx+1:], func(screen browserScreen) bool {
					return screen.state == StateChooseMFAPage
				})
			b.saveMFAPickerTransition()
			target := b.screenStack[idx]
			target.state = b.resolveRestoredLandingState(target, leftMFAPicker)
			zerolog.Ctx(ctx).Debug().
				Str("state", string(b.State)).
				Str("tag", tag).
				Str("new_state", string(target.state)).
				Msg("Unwinding to native Bloks screen")
			clear(b.screenStack[idx:])
			b.screenStack = b.screenStack[:idx]
			b.setScreen(target)
			b.pendingIncorrectPassword = false
			for _, cb := range dismissCallbacks {
				if b.State == StateSuccess || b.State == StateDialog {
					break
				}
				if err := cb(ctx); err != nil {
					return err
				}
			}
			return nil
		},
		HandleVariableChange: func(ctx context.Context, name string, value *BloksScriptLiteral) error {
			switch name {
			case "BLOKS_TWO_STEP_VERIFICATION_ENTER_CODE:error_message":
				switch b.State {
				case StateTOTPPage, StateSMSPage, StateWhatsAppPage, StateBackupCodePage:
				default:
					return nil
				}
				msg, ok := value.Value().(string)
				if !ok {
					return fmt.Errorf("non-string code error: %T", value.Value())
				}
				if msg == "" {
					return nil
				}
				b.LastError = l10n.Unlocalized(strings.TrimSuffix(msg, "."))
			case "BLOKS_AUTH_PLATFORM_ENTER_CODE:error_message":
				if b.State != StateCodeEntryPage && b.State != StateAuthenticationCodePage {
					break
				}
				msg, ok := value.Value().(string)
				if !ok {
					return fmt.Errorf("non-string email code error: %T", value.Value())
				}
				// Sometimes Facebook will set an empty string to this variable,
				// resetting it, just before making a request that might fail.
				// Except, we already take care of resetting LastError before we
				// trigger Bloks code, and we might have already set up LastError
				// with a default value that we don't want to have reset. So,
				// require a non-empty string.
				if msg == "" {
					return nil
				}
				b.LastError = l10n.Unlocalized(strings.TrimSuffix(msg, "."))
			case "BLOKS_AUTH_PLATFORM_LOGIN_WITH_THIRD_PARTY:error_message":
				if b.State != StateOAuthPage {
					break
				}
				msg, ok := value.Value().(string)
				if !ok {
					return fmt.Errorf("non-string third-party login error: %T", value.Value())
				}
				if msg == "" {
					return nil
				}
				b.LastError = l10n.Unlocalized(strings.TrimSuffix(msg, "."))
			}
			return nil
		},
	}
	return &b, nil
}

var definitelyNotPhoneNumberRegexp = regexp.MustCompile(`^.*[@a-zA-Z].*$`)

var mfaPickerMethods = map[string]bool{
	"Notification on another device": true,
	"Authentication app":             true,
	"Email":                          true,
	"Text message":                   true,
	"Backup code":                    true,
	"WhatsApp":                       true,
	"Verify with Google":             true,
}

// caa.ar.initiate_view renders the same picker with its own labels, and puts a
// profile photo behind the same 1dp border as the rows.
var initiateViewMethods = map[string]string{
	"Get code or link via WhatsApp": "WhatsApp",
	"Get code via email":            "Email",
	"Get code via SMS":              "Text message",
	"Enter password to log in":      "Re-enter password",
	"Log into another account":      "",
}

// FindMFAMethods returns the supported methods on an MFA picker page keyed by
// canonical name, the names in display order, and how many recognised but
// unsupported methods were skipped.
func (bb *BloksBundle) FindMFAMethods(log *zerolog.Logger) (map[string]*BloksTreeComponent, []string, int) {
	foundMethods := map[string]*BloksTreeComponent{}
	methodNames := []string{}
	numIgnored := 0

	if bb.FindDescendant(func(comp *BloksTreeComponent) bool {
		if comp.ComponentID != "bk.data.TextSpan" {
			return false
		}
		return strings.HasPrefix(comp.GetAttribute("text"), "Choose a way to log in")
	}) != nil {
		for _, span := range bb.FindDescendants(FilterByComponent("bk.data.TextSpan")) {
			label := span.GetAttribute("text")
			method, isMethod := initiateViewMethods[label]
			if !isMethod {
				continue
			} else if method == "" {
				log.Warn().Str("mfa_method", label).Msg("Ignoring unsupported MFA method")
				numIgnored += 1
				continue
			} else if foundMethods[method] != nil {
				continue
			}
			foundMethods[method] = span
			methodNames = append(methodNames, method)
		}
		return foundMethods, methodNames, numIgnored
	}

	listItems := bb.FindDescendant(FilterByAttribute(
		"bk.data.TextSpan", "text", "Choose a way to confirm it’s you",
	)).
		FindAncestor(FilterByComponent("bk.components.Collection")).
		FindDescendant(FilterByAttribute("bk.components.BoxDecoration", "border_width", "1dp")).
		FindAncestor(FilterByComponent("bk.components.Flexbox")).
		GetChildren("children")

	for _, item := range listItems {
		span := item.
			FindDescendant(FilterByComponent("bk.components.RichText")).
			GetChildren("spans")[0].
			FindDescendant(FilterByComponent("bk.data.TextSpan"))
		method := span.GetAttribute("text")
		if !mfaPickerMethods[method] {
			log.Warn().Str("mfa_method", method).Msg("Ignoring unsupported MFA method")
			numIgnored += 1
			continue
		}
		foundMethods[method] = span
		methodNames = append(methodNames, method)
	}
	return foundMethods, methodNames, numIgnored
}

func (b *Browser) getCodeInstructions() string {
	return b.profile.codeInstructions(b.CurrentPage)
}

func (b *Browser) getContactPointInstructions() string {
	return b.CurrentPage.
		FindDescendant(func(comp *BloksTreeComponent) bool {
			if comp.ComponentID != "bk.data.TextSpan" {
				return false
			}
			// "Which number" or "Which email"
			return strings.HasPrefix(comp.GetAttribute("text"), "Which ")
		}).
		GetAttribute("text")
}

const dialogActionFieldID = "dialog_action"

func pendingDialogInstructions(dialog *BloksDialog, fallback *l10n.Template) l10n.Message {
	if dialog == nil {
		return fallback.Message()
	}
	parts := make([]string, 0, 2)
	if title := strings.TrimSpace(dialog.Title); title != "" {
		parts = append(parts, title)
	}
	if message := strings.TrimSpace(dialog.Message); message != "" {
		parts = append(parts, message)
	}
	if len(parts) == 0 {
		return fallback.Message()
	}
	return l10n.Unlocalized(strings.Join(parts, "\n\n"))
}

func pendingDialogOptions(dialog *BloksDialog) ([]string, map[string]*BloksDialogButton) {
	options := make([]string, 0, len(dialog.Buttons))
	buttons := make(map[string]*BloksDialogButton, len(dialog.Buttons))
	for idx := range dialog.Buttons {
		button := &dialog.Buttons[idx]
		label := strings.TrimSpace(button.Label)
		if label == "" {
			switch button.Role {
			case "positive":
				label = "Continue"
			case "negative":
				label = "Cancel"
			default:
				label = "Other"
			}
		}
		option := label
		if _, exists := buttons[option]; exists {
			option = fmt.Sprintf("%s (%s)", label, button.Role)
		}
		options = append(options, option)
		buttons[option] = button
	}
	return options, buttons
}

func (b *Browser) DoLoginStep(ctx context.Context, userInput map[string]string) (step *bridgev2.LoginStep, err error) {
	log := zerolog.Ctx(ctx)
	{
		fields := []string{}
		for field := range userInput {
			fields = append(fields, field)
		}
		log.Debug().Str("cur_state", string(b.State)).Strs("user_input", fields).Msg("Executing login step")
	}
	prevState := b.State
	prevPage := b.CurrentPage
	prevPageTransitionCount := b.PageTransitionCount
	if b.State != StateMFALandingPage {
		b.mfaPickerTransition = nil
	}
	switch b.State {

	case StateDialog:
		dialog := b.PendingDialog
		if dialog == nil {
			return nil, fmt.Errorf("dialog state has no pending dialog")
		}
		options, buttons := pendingDialogOptions(dialog)
		if len(options) == 0 {
			return nil, fmt.Errorf("native dialog has no actions")
		}
		selected := userInput[dialogActionFieldID]
		if selected == "" {
			step = &bridgev2.LoginStep{
				Type:         bridgev2.LoginStepTypeUserInput,
				StepID:       b.stepID("dialog"),
				Instructions: pendingDialogInstructions(dialog, b.profile.dialogInstruction),
				UserInputParams: &bridgev2.LoginUserInputParams{
					Fields: []bridgev2.LoginInputDataField{{
						ID:           dialogActionFieldID,
						Name:         msgFieldDialogActionName.Message(),
						Type:         bridgev2.LoginInputFieldTypeSelect,
						DefaultValue: options[0],
						Options:      bridgev2.UnlocalizedOptions(options...),
					}},
				},
			}
			break
		}
		log.Info().Str("dialog_action", selected).Msg("Picked option from dialog")
		button := buttons[selected]
		if button == nil {
			return nil, fmt.Errorf("unknown dialog action")
		}
		delete(userInput, dialogActionFieldID)
		b.PendingDialog = nil
		b.State = b.DialogPreviousState
		b.DialogPreviousState = StateUnknown
		if button.Callback != nil {
			if err = button.Callback(ctx); err != nil {
				return nil, fmt.Errorf("executing dialog action: %w", err)
			}
		}

	case StateTestCaptcha:
		if userInput["captcha_code"] == "" {
			step = &bridgev2.LoginStep{
				Type:         bridgev2.LoginStepTypeUserInput,
				StepID:       b.stepID("captcha"),
				Instructions: msgStepTestCaptchaInstructions.Message(),
				UserInputParams: &bridgev2.LoginUserInputParams{
					Attachments: []*bridgev2.LoginUserInputAttachment{
						{
							Type:     event.MsgImage,
							FileName: "captcha.png",
							Content:  debugImageCaptcha,
							Info: bridgev2.LoginUserInputAttachmentInfo{
								MimeType: "image/png",
								Width:    280,
								Height:   70,
								Size:     len(debugImageCaptcha),
							},
						}, {
							Type:     event.MsgAudio,
							FileName: "captcha.ogg",
							Content:  debugAudioCaptcha,
							Info: bridgev2.LoginUserInputAttachmentInfo{
								MimeType: "audio/ogg",
								Size:     len(debugAudioCaptcha),
							},
						},
					},
					Fields: []bridgev2.LoginInputDataField{
						{ID: "captcha_code", Name: msgFieldCaptchaCodeName.Message(), Type: bridgev2.LoginInputFieldTypeCaptchaCode},
					},
				},
			}
			break
		}
		b.State = b.profile.initialState

	case StateInitialInstagram:
		rpc := "com.bloks.www.caa.login.login_homepage"
		appDoc, err := GetBloksAppDoc(b.Config.Platform)
		if err != nil {
			return nil, fmt.Errorf("initial request: %w", err)
		}
		page, err := b.Config.MakeBloksRequest(
			ctx,
			appDoc,
			rpc,
			b.instagramDirectLoginParams(),
			b.Bridge.DeviceID,
			b.Bridge.FamilyDeviceID,
		)
		if err != nil {
			return nil, fmt.Errorf("rpc %s: %w", rpc, err)
		}
		if err = b.Bridge.DisplayNewScreen(ctx, rpc, "", page, b.CurrentPage.GetInterpreter()); err != nil {
			return nil, fmt.Errorf("displaying initial Instagram login screen: %w", err)
		}

	case StateInitialMessenger:
		rpc := "com.bloks.www.bloks.caa.login.process_client_data_and_redirect"
		actionDoc, err := GetBloksActionDoc(b.Config.Platform)
		if err != nil {
			return nil, fmt.Errorf("initial request: %w", err)
		}
		params, err := b.initialLoginParams()
		if err != nil {
			return nil, fmt.Errorf("initial request: %w", err)
		}
		action, err := b.Config.MakeBloksRequest(ctx, actionDoc, rpc, params, b.Bridge.DeviceID, b.Bridge.FamilyDeviceID)
		if err != nil {
			return nil, fmt.Errorf("rpc %s: %w", rpc, err)
		}

		// Set up the action bundle as if it's the "current page", just so we have this
		// variable non-null and can reference it later. Even though it's really an action,
		// not a page.
		b.CurrentPage = action

		err = action.SetupInterpreter(ctx, b.Bridge, nil, true)
		if err != nil {
			return nil, fmt.Errorf("setup %s interpreter: %w", b.State, err)
		}

		_, err = action.Interpreter.Evaluate(ctx, action.Action())
		if err != nil {
			return nil, fmt.Errorf("initial action: %w", err)
		}

	case StateLandingPage:
		existingProfile := b.CurrentPage.
			FindDescendant(FilterByAttribute("bk.data.TextSpan", "text", "I already have a profile")).
			FindContainingButton()
		if existingProfile == nil {
			return nil, errors.New("couldn't find the existing profile button")
		}
		err = existingProfile.TapButton(ctx, b.CurrentPage.Interpreter)
		if err != nil {
			return nil, fmt.Errorf("tapping existing Instagram profile button: %w", err)
		}

	case StateEmailPasswordPage:
		username := userInput["username"]
		password := userInput["password"]
		if username == "" || password == "" {
			step = b.credentialsStep()
			break
		}

		if !definitelyNotPhoneNumberRegexp.MatchString(username) {
			return nil, loginerrors.PhoneNumber
		}
		if strings.Contains(username, ":") { // covers MXIDs
			return nil, b.profile.errors.InvalidUsername
		}

		// Set up in case we don't navigate to a new page successfully
		delete(userInput, "username")
		delete(userInput, "password")
		b.SubmittedUsername = username
		b.SubmittedPassword = password
		b.LastError = b.profile.loginRejected

		err = b.CurrentPage.
			FindDescendant(FilterByAttribute("bk.components.TextInput", "html_name", "email")).
			FillInput(ctx, b.CurrentPage.Interpreter, username)
		if err != nil {
			return nil, fmt.Errorf("filling email input: %w", err)
		}

		err = b.CurrentPage.
			FindDescendant(FilterByAttribute("bk.components.TextInput", "html_name", "password")).
			FillInput(ctx, b.CurrentPage.Interpreter, password)
		if err != nil {
			return nil, fmt.Errorf("filling password input: %w", err)
		}

		err = b.CurrentPage.
			FindDescendant(FilterByAttribute("bk.data.TextSpan", "text", "Log in")).
			FindContainingButton().
			TapButton(ctx, b.CurrentPage.Interpreter)
		if err != nil {
			errorKind, safeDetail := instagramLoginSubmissionErrorDiagnostic(err)
			b.profile.logCredentialSubmissionError(log, err, errorKind, safeDetail)
			if b.profile.isCheckpointRejection(err) {
				b.LastError = b.profile.loginRejected
			} else if isInvalidCredentialsError(err) {
				b.LastError = msgErrInvalidCredentials.Message()
			} else if strings.Contains(err.Error(), "isn’t connected to an account") || strings.Contains(err.Error(), "isn't connected to an account") {
				// Note matching both unicode + ASCII apostrophe - unicode appears to be what Meta uses
				b.LastError = b.notConnectedMessage(username)
			} else if strings.Contains(err.Error(), "com.bloks.www.caa.assistive_login_confirmation") {
				// Facebook tries to send us to this screen when they think we are
				// demonstrating substantial incompetence at entering an email
				// address, like not putting a domain after the at-sign. It really
				// just means the email address isn't valid though so let's report
				// it like that.
				//
				// Technically we don't know that's the ONLY case where this screen
				// comes up, but it's the only one sighted thus far. Update this if
				// something new is discovered.
				b.LastError = msgErrInvalidEmail.Message()
			} else if errorKind == "rate_limited" {
				return nil, loginerrors.RateLimited
			} else {
				return nil, b.profile.unhandledCredentialError(err, errorKind, safeDetail)
			}
		}

	case StateAuthenticationConfirm:
		if state := authenticationConfirmationPageState(b.CurrentPage); state != StateAuthenticationConfirm {
			b.State = state
			break
		}
		btn, clickableTextCount := findAuthenticationConfirmationButton(b.CurrentPage)
		if btn == nil && b.profile.isInstagram &&
			b.CurrentPage.FindDescendant(FilterByAttribute("bk.data.TextSpan", "text", "Check your SMS")) != nil {
			btn = b.CurrentPage.FindDescendant(FilterByAttribute("bk.data.TextSpan", "text", "Try another way")).FindContainingButton()
			if btn != nil {
				if err = ctx.Err(); err != nil {
					return nil, err
				}
				choice := userInput["confirmation_action"]
				if choice == "" {
					step = &bridgev2.LoginStep{
						Type:   bridgev2.LoginStepTypeUserInput,
						StepID: b.stepID("confirmation_action"),
						Instructions: b.stepInstructions("", instructionTemplates{
							msgStepIGConfirmationInstructions, msgStepIGConfirmationErrorInstructions,
						}),
						UserInputParams: &bridgev2.LoginUserInputParams{
							Fields: []bridgev2.LoginInputDataField{{
								ID: "confirmation_action", Name: msgFieldConfirmationActionName.Message(), Type: bridgev2.LoginInputFieldTypeSelect,
								Options: []bridgev2.LoginInputOption{{Value: "Try another way", Label: msgFieldConfirmationActionOptionAnother.Message()}},
							}},
						},
					}
					break
				}
				if choice != "Try another way" {
					return nil, fmt.Errorf("invalid authentication confirmation action")
				}
				delete(userInput, "confirmation_action")
				b.LastError = msgErrNoAnotherMethod.Message()
			}
		}
		if btn == nil {
			return nil, fmt.Errorf(
				"couldn't find authentication confirmation action (clickable_text_count=%d)",
				clickableTextCount,
			)
		}
		err = btn.TapButton(ctx, b.CurrentPage.Interpreter)
		if err != nil {
			return nil, fmt.Errorf("tapping authentication confirmation button: %w", err)
		}

	case StateAccountSelectionPage:
		foundAccounts, accountNames, clickableTextCount := findAccountSelectionOptions(b.CurrentPage)
		if len(accountNames) == 0 {
			return nil, fmt.Errorf(
				"couldn't find accounts on account selection page (clickable_text_count=%d)",
				clickableTextCount,
			)
		}

		selectedAccount := userInput["account"]
		if selectedAccount == "" && len(accountNames) == 1 {
			selectedAccount = accountNames[0]
		}
		if selectedAccount == "" {
			step = &bridgev2.LoginStep{
				Type:         bridgev2.LoginStepTypeUserInput,
				StepID:       b.stepID("account_selection"),
				Instructions: b.profile.accountSelection.Message(),
				UserInputParams: &bridgev2.LoginUserInputParams{
					Fields: []bridgev2.LoginInputDataField{
						{
							ID: "account", Name: msgFieldAccountName.Message(), Type: bridgev2.LoginInputFieldTypeSelect,
							Options: bridgev2.UnlocalizedOptions(accountNames...),
						},
					},
				},
			}
			break
		}
		log.Info().Str("account", selectedAccount).Msg("Picked account from account selection page")

		selectedButton := foundAccounts[selectedAccount]
		if selectedButton == nil {
			return nil, errors.New("invalid account selection")
		}
		delete(userInput, "account")
		err = selectedButton.TapButton(ctx, b.CurrentPage.Interpreter)
		if err != nil {
			return nil, fmt.Errorf("tapping selected account: %w", err)
		}

	case StateAccountRecoveryPage:
		return nil, b.profile.errors.AccountRecovery

	case StatePasswordFormPage:
		password := userInput["password"]
		if password == "" && b.previousScreen().state == StateSuggestedAccountPage {
			password = b.SubmittedPassword
		}
		b.SubmittedPassword = ""
		if password == "" {
			step = &bridgev2.LoginStep{
				Type:         bridgev2.LoginStepTypeUserInput,
				StepID:       b.stepID("password"),
				Instructions: b.stepInstructions("", b.profile.passwordInstruction),
				UserInputParams: &bridgev2.LoginUserInputParams{
					Fields: []bridgev2.LoginInputDataField{
						{ID: "password", Name: msgFieldPasswordName.Message(), Type: bridgev2.LoginInputFieldTypePassword, AutofillDomain: b.profile.autofillDomain},
					},
				},
			}
			break
		}

		delete(userInput, "password")
		b.LastError = b.profile.loginRejected

		err = b.CurrentPage.
			FindDescendant(FilterByAttribute("bk.components.TextInput", "html_name", "password")).
			FillInput(ctx, b.CurrentPage.Interpreter, password)
		if err != nil {
			return nil, fmt.Errorf("filling password input: %w", err)
		}

		err = b.CurrentPage.
			FindDescendant(FilterByAttribute("bk.data.TextSpan", "text", "Log in")).
			FindContainingButton().
			TapButton(ctx, b.CurrentPage.Interpreter)
		if err != nil {
			if isInvalidCredentialsError(err) {
				b.LastError = msgErrIncorrectPassword.Message()
			} else {
				return nil, fmt.Errorf("tapping password form log in button: %w", err)
			}
		}

	case StateCodeEntryPage, StateAuthenticationCodePage:
		codeState := b.State
		if codeState == StateAuthenticationCodePage && b.profile.isInstagram {
			var handled bool
			step, handled, err = b.handleAuthenticationCodeOptions(ctx, userInput)
			if err != nil {
				return nil, err
			} else if handled {
				break
			}
		}
		otpCode := userInput["otp_code"]
		if otpCode == "" {
			remoteInstructions := ""
			if codeState == StateAuthenticationCodePage && b.profile.isInstagram {
				remoteInstructions = authenticationCodeInstructions(b.CurrentPage)
			}
			if remoteInstructions == "" {
				remoteInstructions = b.getCodeInstructions()
			}
			step = &bridgev2.LoginStep{
				Type:         bridgev2.LoginStepTypeUserInput,
				StepID:       b.stepID("otp_code"),
				Instructions: b.stepInstructions(remoteInstructions, b.profile.codeInstruction),
				UserInputParams: &bridgev2.LoginUserInputParams{
					CanCancel: b.MFACanGoBack || (codeState == StateAuthenticationCodePage && b.AuthCodeEntryChosen),
					Fields: []bridgev2.LoginInputDataField{
						{
							ID:   "otp_code",
							Name: b.profile.codeFieldName.Message(),
							Type: bridgev2.LoginInputFieldType2FACode,
						},
					},
				},
			}
			break
		}

		// Set up in case we don't navigate to a new page successfully
		delete(userInput, "otp_code")
		b.LastError = b.rejectedCodeMessage()

		input := b.CurrentPage.
			FindDescendant(func(comp *BloksTreeComponent) bool {
				if comp.ComponentID != "bk.components.TextInput" {
					return false
				}
				return comp.FindDescendant(FilterByAttribute(
					"bk.components.AccessibilityExtension", "label", "Enter code",
				)) != nil
			})
		input = b.profile.fallbackCodeInput(b.CurrentPage, input)

		continueButton := b.CurrentPage.
			FindDescendant(FilterByAttribute("bk.data.TextSpan", "text", "Continue")).
			FindContainingButton()
		b.profile.prepareCodeSubmission(b, continueButton, log, "code-submission")

		err := input.FillInput(ctx, b.CurrentPage.Interpreter, otpCode)
		if err != nil {
			return nil, fmt.Errorf("filling otp code input: %w", err)
		}

		actionRPCCountBefore := b.ActionRPCCount
		err = continueButton.TapButton(ctx, b.CurrentPage.Interpreter)
		if err == nil {
			err = b.profile.retryStalledCodeSubmission(
				ctx, b, input, continueButton, otpCode, codeState, actionRPCCountBefore, log,
			)
		}
		if err != nil {
			log.Debug().Err(err).Msg("Got error from OTP code submission")
			if resetErr := b.passwordResetRequiredError(); resetErr != nil {
				return nil, resetErr
			}
			if strings.Contains(err.Error(), "Please re-enter") {
				// retry
			} else if isInvalidCredentialsError(err) {
				return nil, b.uninformativeLoginError("otp submit invalid username/password")
			} else if strings.Contains(err.Error(), "An unexpected error occurred") {
				return nil, b.uninformativeLoginError("otp submit unexpected error")
			} else {
				return nil, fmt.Errorf("tapping continue: %w", err)
			}
		}
		b.profile.finishCodeSubmission(b, codeState, actionRPCCountBefore)

	case StateBackupCodePage:
		backupCode := userInput["backup_code"]
		if backupCode == "" {
			step = &bridgev2.LoginStep{
				Type:   bridgev2.LoginStepTypeUserInput,
				StepID: b.stepID("backup_code"),
				Instructions: b.stepInstructions("", instructionTemplates{
					msgStepBackupCodeInstructions, msgStepBackupCodeErrorInstructions,
				}),
				UserInputParams: &bridgev2.LoginUserInputParams{
					CanCancel: b.MFACanGoBack,
					Fields: []bridgev2.LoginInputDataField{
						{ID: "backup_code", Name: msgFieldBackupCodeName.Message(), Type: bridgev2.LoginInputFieldType2FACode},
					},
				},
			}
			break
		}

		// Set up in case we don't navigate to a new page successfully
		delete(userInput, "backup_code")
		b.LastError = b.rejectedCodeMessage()

		input := b.CurrentPage.
			FindDescendant(func(comp *BloksTreeComponent) bool {
				if comp.ComponentID != "bk.components.TextInput" {
					return false
				}
				return comp.FindDescendant(FilterByAttribute(
					"bk.components.AccessibilityExtension", "label", "Code",
				)) != nil
			})
		if input == nil {
			input = b.CurrentPage.FindDescendant(FilterByComponent("bk.components.TextInput"))
		}
		err := input.FillInput(ctx, b.CurrentPage.Interpreter, backupCode)
		if err != nil {
			return nil, fmt.Errorf("filling backup code input: %w", err)
		}

		err = b.CurrentPage.
			FindDescendant(FilterByAttribute("bk.data.TextSpan", "text", "Continue")).
			FindContainingButton().
			TapButton(ctx, b.CurrentPage.Interpreter)
		if err != nil {
			return nil, fmt.Errorf("tapping continue: %w", err)
		}

	case StateCaptchaPage:
		captchaCode := userInput["captcha_code"]
		if captchaCode == "" {
			img := b.CurrentPage.FindDescendant(FilterByAttribute("bk.components.Image", "unique_id", "i:com.bloks.www.two_step_verification.enter_text_captcha_code/p:captcha_image"))
			if img == nil {
				img = b.CurrentPage.FindDescendant(FilterByAttribute("bk.components.Image", "scale_type", "stretch"))
			}
			if img == nil {
				return nil, fmt.Errorf("can't find captcha image")
			}
			imageURL := img.GetDynamicAttribute(ctx, b.CurrentPage.Interpreter, "url")
			if imageURL == "" {
				return nil, fmt.Errorf("captcha image has no url")
			}
			log.Trace().Str("image_url", imageURL).Msg("Found image captcha")

			audio := b.CurrentPage.FindDescendant(func(comp *BloksTreeComponent) bool {
				if comp.ComponentID != "bk.data.TextSpan" {
					return false
				}
				return strings.EqualFold(comp.GetAttribute("text"), "play audio")
			})
			if audio == nil {
				return nil, fmt.Errorf("can't find audio text")
			}
			clickable := audio.FindDescendant(FilterByComponent("bk.style.textspan.ClickableStyle"))
			if clickable == nil {
				return nil, fmt.Errorf("audio text is not clickable")
			}
			onClick := clickable.GetScript("on_click")
			if onClick == nil {
				return nil, fmt.Errorf("no on_click on audio text")
			}
			b.DisplayedURL = ""
			_, err := b.CurrentPage.Interpreter.Evaluate(ctx, &onClick.AST)
			if err != nil {
				return nil, fmt.Errorf("clicking on audio text: %w", err)
			}
			if b.DisplayedURL == "" {
				return nil, fmt.Errorf("clicking on audio text failed to open url")
			}
			audioURL := strings.Replace(b.DisplayedURL, "/player/", "/", 1)
			log.Trace().Str("audio_url", audioURL).Msg("Found audio captcha")

			imageBytes, imageMime, err := b.Config.FetchAsset(ctx, imageURL)
			if err != nil {
				return nil, fmt.Errorf("error fetching image response: %w", err)
			}
			if !strings.HasPrefix(imageMime, "image/") {
				return nil, fmt.Errorf("bad image captcha mime type %s", imageMime)
			}
			imageFilename := "captcha" + exmime.ExtensionFromMimetype(imageMime)

			audioBytes, audioMime, err := b.Config.FetchAsset(ctx, audioURL)
			if err != nil {
				return nil, fmt.Errorf("error fetching audio response: %w", err)
			}
			if !strings.HasPrefix(audioMime, "audio/") {
				return nil, fmt.Errorf("bad audio captcha mime type %s", audioMime)
			}
			audioFilename := "captcha" + exmime.ExtensionFromMimetype(audioMime)

			var imageWidth, imageHeight int
			imageMeta, _, err := image.DecodeConfig(bytes.NewReader(imageBytes))
			if err == nil {
				imageWidth = imageMeta.Width
				imageHeight = imageMeta.Height
			}

			instructions := b.profile.captchaInstruction.Message()
			if !b.LastError.IsZero() {
				instructions = b.LastError
			}
			step = &bridgev2.LoginStep{
				Type:         bridgev2.LoginStepTypeUserInput,
				StepID:       b.stepID("captcha"),
				Instructions: instructions,
				UserInputParams: &bridgev2.LoginUserInputParams{
					Attachments: []*bridgev2.LoginUserInputAttachment{
						{
							Type:     event.MsgImage,
							FileName: imageFilename,
							Content:  imageBytes,
							Info: bridgev2.LoginUserInputAttachmentInfo{
								MimeType: imageMime,
								Width:    imageWidth,
								Height:   imageHeight,
								Size:     len(imageBytes),
							},
						},
						{
							Type:     event.MsgAudio,
							FileName: audioFilename,
							Content:  audioBytes,
							Info: bridgev2.LoginUserInputAttachmentInfo{
								MimeType: audioMime,
								Size:     len(audioBytes),
							},
						},
					},
					Fields: []bridgev2.LoginInputDataField{
						{ID: "captcha_code", Name: msgFieldCaptchaCodeName.Message(), Type: bridgev2.LoginInputFieldTypeCaptchaCode},
					},
				},
			}
			break
		}

		// Set up in case we don't navigate to a new page successfully
		delete(userInput, "captcha_code")
		b.LastError = msgErrCaptchaRejected.Render(l10n.Params{"service": b.profile.serviceName})

		input := b.CurrentPage.
			FindDescendant(func(comp *BloksTreeComponent) bool {
				if comp.ComponentID != "bk.components.TextInput" {
					return false
				}
				return comp.FindDescendant(FilterByAttribute(
					"bk.components.AccessibilityExtension", "label", "Enter characters",
				)) != nil
			})
		if input == nil {
			input = b.CurrentPage.FindDescendant(FilterByComponent("bk.components.TextInput"))
		}
		err := input.
			FillInput(ctx, b.CurrentPage.Interpreter, captchaCode)
		if err != nil {
			return nil, fmt.Errorf("filling captcha code input: %w", err)
		}

		err = b.CurrentPage.
			FindDescendant(FilterByAttribute("bk.data.TextSpan", "text", "Continue")).
			FindContainingButton().
			TapButton(ctx, b.CurrentPage.Interpreter)
		if err != nil {
			// The entrypoint_async RPC is sometimes rejected with a generic "server
			// error field_exception" response when transitioning from the captcha page
			// to the MFA landing page. The error can be reproduced on the official
			// Messenger iOS app so it is not a bridge issue. Entering the wrong captcha
			// produces a different, non-error response - so we know there is nothing
			// the user could do to cause this, it is purely Meta's fault.
			if strings.Contains(err.Error(), "Query Error") {
				return nil, b.uninformativeLoginError("captcha submit query error")
			}
			// Sometimes just for spice, they will throw you a "Wrong Credentials" /
			// "Invalid username or password" error here, even though what you submitted
			// was a captcha rather than a username or password. And of course this
			// happens even if you gave the correct password. If you actually gave a
			// wrong password, it would have errored out at the password step, if we get
			// the same error here, it means the Zuck says no.
			if isInvalidCredentialsError(err) {
				return nil, b.uninformativeLoginError("captcha submit invalid username/password")
			}
			// Another kind of lie that we can get from Facebook.
			if strings.Contains(err.Error(), "An unexpected error occurred") {
				return nil, b.uninformativeLoginError("captcha submit unexpected error")
			}
			return nil, fmt.Errorf("tapping continue: %w", err)
		}

	case StateReCaptchaPage:
		webview := b.CurrentPage.FindDescendantIncludingEmbedded(FilterByComponent("webview", "iosWebview"))
		if webview == nil {
			log.Warn().Msg("Can't find reCAPTCHA webview")
			return nil, b.profile.errors.ReCaptcha
		}
		token := userInput["recaptcha_token"]
		if token == "" {
			url := webview.GetDynamicAttribute(ctx, b.CurrentPage.Interpreter, "url")
			if url == "" {
				return nil, fmt.Errorf("reCAPTCHA webview has no URL")
			}
			step = &bridgev2.LoginStep{
				Type:         bridgev2.LoginStepTypeCookies,
				StepID:       b.stepID("recaptcha"),
				Instructions: msgStepReCaptchaInstructions.Message(),
				CookiesParams: &bridgev2.LoginCookiesParams{
					URL: url,
					Fields: []bridgev2.LoginCookieField{{
						ID:       "recaptcha_token",
						Required: true,
						Sources:  []bridgev2.LoginCookieFieldSource{{Type: bridgev2.LoginCookieTypeSpecial, Name: "recaptcha_token"}},
					}},
					ExtractJS: `new Promise((resolve, reject) => {
						window.FbLoginRecaptcha = {
							onRecaptcha: data => {
								try {
									resolve({recaptcha_token: JSON.parse(data)["g-recaptcha-response"]});
								} catch (err) {
									reject(err);
								}
							}
						}
					})`,
				},
			}
			break
		}
		callback := webview.GetScript("callback")
		if callback == nil {
			return nil, fmt.Errorf("reCAPTCHA webview has no callback")
		}
		delete(userInput, "recaptcha_token")
		if _, err = b.CurrentPage.Interpreter.Evaluate(InterpBindArgs(ctx, token), &callback.AST); err != nil {
			return nil, fmt.Errorf("submitting reCAPTCHA token: %w", err)
		}

	case StateMFALandingPage:
		if b.mfaPickerTransition != nil {
			if err := b.finishMFAPickerTransition(); err != nil {
				return nil, err
			}
			delete(userInput, "mfatype")
			return b.DoLoginStep(ctx, userInput)
		}
		if b.profile.hasMFAMethodsOnLanding(b.CurrentPage) {
			b.pendingIncorrectPassword = hasVisibleIncorrectPasswordText(ctx, b.CurrentPage)
			b.State = StateChooseMFAPage
			break
		}
		btn := b.CurrentPage.
			FindDescendant(FilterByAttribute("bk.data.TextSpan", "text", "Try another way")).
			FindContainingButton()
		// The scuffed AFAD page may also act as an MFA landing page instead, but we can't
		// tell until we see whether or not there is a button that would take us to the MFA
		// method selection page. If there is, we'll follow it like in the non-AP case,
		// otherwise we'll just treat this as a mandatory AFAD page.
		if btn == nil {
			b.State = StateAFADPage
			break
		}
		err := btn.TapButton(ctx, b.CurrentPage.Interpreter)
		if err != nil {
			return nil, fmt.Errorf("tapping method selection button: %w", err)
		}

	case StateChooseMFAPage:
		foundMethods, methodNames, numIgnored := b.profile.findMFAMethods(b.CurrentPage, log)
		b.MFACanGoBack = false

		if len(foundMethods) == 0 {
			if numIgnored > 0 {
				return nil, b.profile.errors.NoSupportedMFA
			} else if b.previousScreen().state == StatePasskeyPage {
				return nil, b.profile.errors.MandatoryPasskey
			}
			return nil, fmt.Errorf("couldn't find any mfa types at all")
		}

		var landingMethod string
		landingState := StateUnknown
		if prev := b.previousScreen(); prev.state == StateMFALandingPage {
			landingState = b.profile.twoStepEntrypointState(prev.page)
			if i := slices.IndexFunc(methodNames, func(name string) bool { return mfaMethodPageState(name) == landingState }); i >= 0 {
				landingMethod = methodNames[i]
			}
		}

		if b.pendingIncorrectPassword {
			b.pendingIncorrectPassword = false
			if b.LastError.IsZero() {
				b.LastError = msgErrIncorrectPassword.Message()
			}
		}

		chosenMethod := userInput["mfatype"]
		if chosenMethod == "" && len(foundMethods) == 1 && b.LastError.IsZero() {
			chosenMethod = methodNames[0]
		}
		if chosenMethod == "" {
			step = &bridgev2.LoginStep{
				Type:   bridgev2.LoginStepTypeUserInput,
				StepID: b.stepID("mfa_type"),
				Instructions: b.stepInstructions("", instructionTemplates{
					msgStepMFATypeInstructions, msgStepMFATypeErrorInstructions,
				}),
				UserInputParams: &bridgev2.LoginUserInputParams{
					Fields: []bridgev2.LoginInputDataField{
						{
							ID: "mfatype", Name: msgFieldMFATypeName.Message(), Type: bridgev2.LoginInputFieldTypeSelect,
							DefaultValue: landingMethod,
							Options:      bridgev2.UnlocalizedOptions(methodNames...),
						},
					},
				},
			}
			break
		}
		log.Info().Str("mfatype", chosenMethod).Msg("Picked MFA method from MFA selection page")

		if foundMethods[chosenMethod] == nil {
			return nil, b.profile.invalidMFAMethodError(chosenMethod)
		}
		delete(userInput, "mfatype")
		b.LastError = l10n.Message{}
		if chosenMethod == landingMethod {
			log.Debug().Str("state", string(landingState)).Msg("Returning to the code page Meta opened first")
			b.popScreen(landingState)
			b.MFACanGoBack = len(foundMethods) > 1
			break
		}

		b.MFACanGoBack = len(foundMethods) > 1
		pickerPage := b.CurrentPage
		var sessionStoreSnapshot map[string]*BloksScriptLiteral
		var localVarsSnapshot map[BloksVariableID]*BloksScriptLiteral
		if pickerPage.Interpreter != nil {
			sessionStoreSnapshot = cloneBloksLiteralMap(pickerPage.Interpreter.SessionStore, 0)
			localVarsSnapshot = cloneBloksLiteralMap(pickerPage.Interpreter.LocalVars, 0)
		}
		restorePickerState := func() {
			if b.State != StateChooseMFAPage || b.CurrentPage != pickerPage || pickerPage.Interpreter == nil {
				return
			}
			if pickerPage.Interpreter.SessionStore != nil && sessionStoreSnapshot != nil {
				clear(pickerPage.Interpreter.SessionStore)
				maps.Copy(pickerPage.Interpreter.SessionStore, sessionStoreSnapshot)
			}
			if pickerPage.Interpreter.LocalVars != nil && localVarsSnapshot != nil {
				maps.Copy(pickerPage.Interpreter.LocalVars, localVarsSnapshot)
			}
		}
		err := foundMethods[chosenMethod].
			FindContainingButton().
			TapButton(ctx, b.CurrentPage.Interpreter)
		if err != nil {
			b.restoreMFAPicker(b.mfaPickerTransition)
			b.mfaPickerTransition = nil
			restorePickerState()
			return nil, b.profile.mfaMethodTapError(chosenMethod, err)
		}
		if err = b.finishMFAPickerTransition(); err != nil {
			return nil, err
		}
		if !b.LastError.IsZero() || !b.profile.shouldContinueAfterMFAMethod(b.State) {
			if b.PageTransitionCount == prevPageTransitionCount {
				restorePickerState()
			}
			break
		}

		err = b.CurrentPage.
			FindDescendant(FilterByAttribute("bk.data.TextSpan", "text", "Continue")).
			FindContainingButton().
			TapButton(ctx, b.CurrentPage.Interpreter)
		var checkpointErr CheckpointError
		toast, isToast := errors.AsType[ToastError](err)
		if err != nil && (errors.As(err, &checkpointErr) || !isToast && !strings.HasSuffix(err.Error(), ": Please try again.")) {
			b.restoreMFAPicker(b.mfaPickerTransition)
			b.mfaPickerTransition = nil
			restorePickerState()
			return nil, fmt.Errorf("tapping continue button: %w", err)
		}
		if err = b.finishMFAPickerTransition(); err != nil {
			return nil, err
		}
		if b.PageTransitionCount == prevPageTransitionCount {
			restorePickerState()
			b.LastError = msgErrMFAMethodRejected.Render(l10n.Params{"service": b.profile.serviceName})
			if isToast {
				b.LastError = toastMessage(toast)
			}
		}

	case StateTOTPPage:
		totpCode := userInput["totp_code"]
		if totpCode == "" {
			step = &bridgev2.LoginStep{
				Type:   bridgev2.LoginStepTypeUserInput,
				StepID: b.stepID("totp"),
				Instructions: b.stepInstructions("", instructionTemplates{
					msgStepTOTPInstructions, msgStepTOTPErrorInstructions,
				}),
				UserInputParams: &bridgev2.LoginUserInputParams{
					CanCancel: b.MFACanGoBack,
					Fields: []bridgev2.LoginInputDataField{
						{ID: "totp_code", Name: msgFieldTOTPCodeName.Message(), Type: bridgev2.LoginInputFieldType2FACode, AutofillDomain: b.profile.autofillDomain},
					},
				},
			}
			break
		}

		// Set up in case we don't navigate to a new page successfully
		delete(userInput, "totp_code")
		b.LastError = b.rejectedCodeMessage()

		input := b.CurrentPage.
			FindDescendant(func(comp *BloksTreeComponent) bool {
				if comp.ComponentID != "bk.components.TextInput" {
					return false
				}
				return comp.FindDescendant(FilterByAttribute(
					"bk.components.AccessibilityExtension", "label", "Code",
				)) != nil
			})

		if input == nil {
			input = b.CurrentPage.
				FindDescendant(func(comp *BloksTreeComponent) bool {
					if comp.ComponentID != "bk.components.TextInput" {
						return false
					}
					return comp.GetAttribute("type") == "number"
				})
		}
		input = b.profile.fallbackCodeInput(b.CurrentPage, input)

		continueButton := b.CurrentPage.
			FindDescendant(FilterByAttribute("bk.data.TextSpan", "text", "Continue")).
			FindContainingButton()
		b.profile.prepareCodeSubmission(b, continueButton, log, "TOTP-submission")

		err := input.FillInput(ctx, b.CurrentPage.Interpreter, totpCode)
		if err != nil {
			return nil, fmt.Errorf("filling mfa code input: %w", err)
		}

		actionRPCCountBefore := b.ActionRPCCount
		err = continueButton.TapButton(ctx, b.CurrentPage.Interpreter)
		if err != nil {
			return nil, fmt.Errorf("tapping continue: %w", err)
		}
		b.profile.finishCodeSubmission(b, StateTOTPPage, actionRPCCountBefore)

	case StateAFADPage:
		notif := findAFADNotification(b.CurrentPage)
		if notif == nil {
			return nil, fmt.Errorf("couldn't find AFAD notification info")
		}
		b.AFADNotification = notif.GetAttribute("text")

		for _, comp := range b.CurrentPage.FindDescendants(func(comp *BloksTreeComponent) bool {
			if comp.ComponentID != "bk.components.VisibilityExtension" {
				return false
			}
			return comp.GetScript("on_appear") != nil
		}) {
			script := comp.GetScript("on_appear")
			_, err := b.CurrentPage.Interpreter.Evaluate(ctx, &script.AST)
			if err != nil {
				return nil, fmt.Errorf("on_appear: %w", err)
			}
		}

		if b.State != StateAFADPage {
			break
		}

		if b.AFADInterval <= 0 {
			return nil, fmt.Errorf("no AFAD timer scheduled")
		}

		// Only display the login step once, keep polling in background
		step = &bridgev2.LoginStep{
			Type:         bridgev2.LoginStepTypeDisplayAndWait,
			StepID:       b.stepID("afad_wait"),
			Instructions: l10n.Unlocalized(b.AFADNotification),
			DisplayAndWaitParams: &bridgev2.LoginDisplayAndWaitParams{
				Type:      bridgev2.LoginDisplayTypeNothing,
				CanCancel: b.MFACanGoBack,
			},
		}
		b.State = StateAFADPageWaiting

	case StateAFADPageWaiting:
		for b.State == StateAFADPageWaiting {
			if b.AFADCallback == nil {
				return nil, loginerrors.AFADStopped
			}
			select {
			case <-time.After(b.AFADInterval):
			case <-ctx.Done():
				if errors.Is(context.Cause(ctx), bridgev2.ErrLoginStepCancelled) {
					return nil, bridgev2.ErrLoginStepCancelled
				}
				return nil, fmt.Errorf("login cancelled while waiting for approval: %w", ctx.Err())
			}
			err := b.AFADCallback(ctx)
			if err != nil {
				if errors.Is(context.Cause(ctx), bridgev2.ErrLoginStepCancelled) {
					return nil, bridgev2.ErrLoginStepCancelled
				} else if ctxErr := ctx.Err(); ctxErr != nil {
					return nil, fmt.Errorf("login cancelled while waiting for approval: %w", ctxErr)
				}
				return nil, fmt.Errorf("AFAD callback: %w", err)
			}
		}

	case StateOAuthPage:
		if b.profile.isInstagram {
			return nil, b.profile.errors.MandatoryOAuth
		}
		oauthButton := b.CurrentPage.
			FindDescendant(FilterByAttribute("bk.data.TextSpan", "text", "Verify with Google")).
			FindContainingButton()
		if oauthButton == nil {
			return nil, fmt.Errorf("couldn't find verify with Google button")
		}

		oauthRedirectURL := strings.TrimSpace(userInput["oauth_token"])
		delete(userInput, "oauth_token")
		if oauthRedirectURL != "" {
			parsed, err := url.Parse(oauthRedirectURL)
			if err != nil {
				return nil, fmt.Errorf("google sign-in returned an invalid redirect URL")
			}
			query := parsed.Query()
			contextData := query.Get("context_data")
			if parsed.Scheme != "fb" || !strings.EqualFold(parsed.Host, "auth-platform-continue") || contextData == "" {
				oauthErr := query.Get("error")
				if oauthErr == "" && parsed.Fragment != "" {
					if frag, fragErr := url.ParseQuery(parsed.Fragment); fragErr == nil {
						oauthErr = frag.Get("error")
					}
				}
				if oauthErr != "" {
					if oauthErr == "access_denied" {
						b.LastError = msgErrGoogleVerificationCancelled.Message()
					} else {
						b.LastError = msgErrGoogleVerificationFailed.Message()
					}
					break
				}
				return nil, fmt.Errorf("google sign-in did not return continuation data")
			}
			b.LastError = msgErrGoogleVerificationFailed.Message()
			if err = b.continueThirdPartyOAuth(ctx, contextData); err != nil {
				return nil, fmt.Errorf("continuing Google verification: %w", err)
			}
			break
		}

		b.DisplayedURL = ""
		err = oauthButton.TapButton(ctx, b.CurrentPage.Interpreter)
		if err != nil {
			return nil, fmt.Errorf("tapping verify: %w", err)
		}

		if b.DisplayedURL == "" {
			return nil, fmt.Errorf("oauth button failed to open url")
		}

		step = &bridgev2.LoginStep{
			Type:   bridgev2.LoginStepTypeCookies,
			StepID: "fi.mau.meta.messengerlite.google_oauth",
			Instructions: b.stepInstructions("", instructionTemplates{
				msgStepGoogleOAuthInstructions, msgStepGoogleOAuthErrorInstructions,
			}),
			CookiesParams: &bridgev2.LoginCookiesParams{
				URL: b.DisplayedURL,
				Fields: []bridgev2.LoginCookieField{{
					ID:       "oauth_token",
					Required: true,
					Sources: []bridgev2.LoginCookieFieldSource{
						{
							Type:            bridgev2.LoginCookieTypeRedirectURL,
							RequestURLRegex: `^fb://auth-platform-continue/`,
						},
						{
							Type: bridgev2.LoginCookieTypeSpecial,
							Name: "oauth_token",
						},
					},
				}},
				ExtractJS: `new Promise((resolve) => {
					const url = new URL(window.location.href);
					const isMetaHost = ["m.facebook.com", "www.facebook.com", "web.facebook.com"].includes(url.hostname);
					if (!isMetaHost || url.pathname !== "/oauth2/redirect/") {
						return;
					}
					const fragment = new URLSearchParams(url.hash.slice(1));
					if (url.searchParams.get("error") || fragment.get("error")) {
						resolve({oauth_token: window.location.href});
					}
				})`,
			},
		}

	case StateSMSPage:
		for _, mount := range b.CurrentPage.FindDescendants(FilterByComponent("bk.components.OnMount")) {
			script := mount.GetScript("on_first_mount")
			if script == nil {
				continue
			}
			_, err := b.CurrentPage.Interpreter.Evaluate(InterpBindThis(ctx, mount), &script.AST)
			if toast, ok := errors.AsType[ToastError](err); ok {
				log.Warn().Err(err).Msg("Meta couldn't send an SMS code")
				if !b.MFACanGoBack {
					return nil, loginerrors.WithMessage(b.profile.errors.NoSMSAvailable, toast.Error())
				} else if err = b.tapTryAnotherWay(ctx); err != nil {
					return nil, err
				}
				b.LastError = toastMessage(toast)
				return b.DoLoginStep(ctx, userInput)
			} else if err != nil {
				if strings.Contains(err.Error(), "We can't send a code right now") {
					return nil, b.profile.errors.NoSMSAvailable
				}
				return nil, fmt.Errorf("sms on_mount script: %w", err)
			}
		}

		// Running the on_mount handlers should have triggered a code to be sent.
		b.State = StateSMSPageAfterSend

	case StateSilentCaptchaPage:
		// This is handled the same way as the SMS page, it should
		// trigger a network request which hopefully leads to something
		// interesting.
		for _, mount := range b.CurrentPage.FindDescendants(FilterByComponent("bk.components.OnMount")) {
			script := mount.GetScript("on_first_mount")
			if script == nil {
				continue
			}
			_, err := b.CurrentPage.Interpreter.Evaluate(InterpBindThis(ctx, mount), &script.AST)
			if err != nil {
				// Sometimes the email/password page redirects us to the captcha
				// page, which then opens a dialog to give the error message.
				//
				// So it's possible that we are getting an error from the captcha
				// process itself, but it's also possible that we are getting a
				// delayed error that Facebook did not show until after the captcha
				// request. We try to detect the latter.
				//
				// If we end up seeing this happen in cases other than the initial
				// email/password screen then we'd want to generalize this code.
				//
				// Warning: I haven't tested the "return to previous screen" logic.
				log.Debug().Err(err).Msg("Got error from no-op captcha on_mount script")
				if isInvalidCredentialsError(err) && b.PreviousState == StateEmailPasswordPage && b.previousScreen().state == StateEmailPasswordPage {
					log.Debug().Str("cur_state", string(b.State)).Str("prev_state", string(b.PreviousState)).Msg("Returning to previous Bloks screen")
					b.popScreen(StateEmailPasswordPage)
					b.LastError = msgErrInvalidCredentials.Message()
				} else {
					return nil, fmt.Errorf("no-op captcha on_mount script: %w", err)
				}
			}
		}

	case StateSMSPageAfterSend:
		smsCode := userInput["sms_code"]
		if smsCode == "" {
			step = &bridgev2.LoginStep{
				Type:         bridgev2.LoginStepTypeUserInput,
				StepID:       b.stepID("sms"),
				Instructions: b.stepInstructions(b.getCodeInstructions(), b.profile.smsInstruction),
				UserInputParams: &bridgev2.LoginUserInputParams{
					CanCancel: b.MFACanGoBack,
					Fields: []bridgev2.LoginInputDataField{
						{ID: "sms_code", Name: msgFieldSMSCodeName.Message(), Type: bridgev2.LoginInputFieldType2FACode},
					},
				},
			}
			break
		}

		// Set up in case we don't navigate to a new page successfully
		delete(userInput, "sms_code")
		b.LastError = b.rejectedCodeMessage()

		input := b.CurrentPage.
			FindDescendant(func(comp *BloksTreeComponent) bool {
				if comp.ComponentID != "bk.components.TextInput" {
					return false
				}
				return comp.FindDescendant(FilterByAttribute(
					"bk.components.AccessibilityExtension", "label", "Code",
				)) != nil
			})

		if input == nil {
			input = b.CurrentPage.
				FindDescendant(func(comp *BloksTreeComponent) bool {
					if comp.ComponentID != "bk.components.TextInput" {
						return false
					}
					return comp.GetAttribute("type") == "number"
				})
		}

		err := input.FillInput(ctx, b.CurrentPage.Interpreter, smsCode)
		if err != nil {
			return nil, fmt.Errorf("filling sms code input: %w", err)
		}

		err = b.CurrentPage.
			FindDescendant(FilterByAttribute("bk.data.TextSpan", "text", "Continue")).
			FindContainingButton().
			TapButton(ctx, b.CurrentPage.Interpreter)
		if err != nil {
			return nil, fmt.Errorf("tapping continue: %w", err)
		}

	case StateChooseContactPointPage:
		buttons := b.CurrentPage.
			FindDescendants(func(comp *BloksTreeComponent) bool {
				switch comp.ComponentID {
				case "bk.components.AccessibilityExtension", "accessibilityExtension":
					return strings.HasPrefix(comp.GetAttribute("label"), "+") || strings.Contains(comp.GetAttribute("label"), "@")
				}
				return false
			})

		foundPoints := map[string]*BloksTreeComponent{}
		pointNames := []string{}
		for _, btn := range buttons {
			point := btn.GetAttribute("label")
			foundPoints[point] = btn
			pointNames = append(pointNames, point)
		}

		if len(pointNames) == 0 {
			return nil, fmt.Errorf("failed to find any contact points on selection page")
		}

		contactPoint := userInput["contact_point"]
		if contactPoint == "" && len(foundPoints) == 1 {
			contactPoint = pointNames[0]
		}
		if contactPoint == "" {
			instructions := l10n.Unlocalized(b.getContactPointInstructions())
			if instructions.Text == "" && b.profile.contactPointInstruction != nil {
				instructions = b.profile.contactPointInstruction.Message()
			}
			step = &bridgev2.LoginStep{
				Type:         bridgev2.LoginStepTypeUserInput,
				StepID:       b.stepID("choose_contact_point"),
				Instructions: instructions,
				UserInputParams: &bridgev2.LoginUserInputParams{
					Fields: []bridgev2.LoginInputDataField{
						{
							ID: "contact_point", Name: msgFieldContactPointName.Message(), Type: bridgev2.LoginInputFieldTypeSelect,
							Options: bridgev2.UnlocalizedOptions(pointNames...),
						},
					},
				},
			}
			break
		}
		log.Info().Str("contact_point", contactPoint).Msg("Picked contact point from selection page")

		if foundPoints[contactPoint] == nil {
			return nil, b.profile.invalidContactPointError(contactPoint)
		}

		err := foundPoints[contactPoint].FindContainingButton().TapButton(ctx, b.CurrentPage.Interpreter)
		if err != nil {
			return nil, fmt.Errorf("tap selected point: %w", err)
		}
		err = b.CurrentPage.
			FindDescendant(FilterByAttribute("bk.data.TextSpan", "text", "Continue")).
			FindContainingButton().
			TapButton(ctx, b.CurrentPage.Interpreter)
		if err != nil {
			return nil, fmt.Errorf("tapping continue button: %w", err)
		}

	case StateWhatsAppPage:
		for _, mount := range b.CurrentPage.FindDescendants(FilterByComponent("bk.components.OnMount")) {
			script := mount.GetScript("on_first_mount")
			if script == nil {
				continue
			}
			_, err := b.CurrentPage.Interpreter.Evaluate(InterpBindThis(ctx, mount), &script.AST)
			if err != nil {
				return nil, fmt.Errorf("whatsapp on_mount script: %w", err)
			}
		}

		// Running the on_mount handlers should have triggered a code to be sent.
		b.State = StateWhatsAppPageAfterSend

	case StateWhatsAppPageAfterSend:
		whatsAppCode := userInput["whatsapp_code"]
		if whatsAppCode == "" {
			step = &bridgev2.LoginStep{
				Type:         bridgev2.LoginStepTypeUserInput,
				StepID:       b.stepID("whatsapp"),
				Instructions: b.stepInstructions(b.getCodeInstructions(), b.profile.whatsAppInstruction),
				UserInputParams: &bridgev2.LoginUserInputParams{
					CanCancel: b.MFACanGoBack,
					Fields: []bridgev2.LoginInputDataField{
						{ID: "whatsapp_code", Name: msgFieldWhatsAppCodeName.Message(), Type: bridgev2.LoginInputFieldType2FACode},
					},
				},
			}
			break
		}

		// Set up in case we don't navigate to a new page successfully
		delete(userInput, "whatsapp_code")
		b.LastError = b.rejectedCodeMessage()

		input := b.CurrentPage.
			FindDescendant(func(comp *BloksTreeComponent) bool {
				if comp.ComponentID != "bk.components.TextInput" {
					return false
				}
				return comp.FindDescendant(FilterByAttribute(
					"bk.components.AccessibilityExtension", "label", "Code",
				)) != nil
			})

		if input == nil {
			input = b.CurrentPage.
				FindDescendant(func(comp *BloksTreeComponent) bool {
					if comp.ComponentID != "bk.components.TextInput" {
						return false
					}
					return comp.GetAttribute("type") == "number"
				})
		}

		err := input.FillInput(ctx, b.CurrentPage.Interpreter, whatsAppCode)
		if err != nil {
			return nil, fmt.Errorf("filling whatsapp code input: %w", err)
		}

		err = b.CurrentPage.
			FindDescendant(FilterByAttribute("bk.data.TextSpan", "text", "Continue")).
			FindContainingButton().
			TapButton(ctx, b.CurrentPage.Interpreter)
		if err != nil {
			return nil, fmt.Errorf("tapping continue: %w", err)
		}

	case StatePasskeyPage:
		btn := b.CurrentPage.
			FindDescendant(FilterByAttribute("bk.data.TextSpan", "text", "Try another way")).
			FindContainingButton()
		if btn == nil {
			return nil, b.profile.errors.MandatoryPasskey
		}
		err := btn.TapButton(ctx, b.CurrentPage.Interpreter)
		if err != nil {
			return nil, fmt.Errorf("tapping try another way button: %w", err)
		}

	case StateSuggestedAccountPage:
		returnScreen, returnStackLen := b.previousScreen(), len(b.screenStack)-1
		// "We couldn't find an account matching the login info you entered, but found an
		// account that closely matches based on your login history". Identifying details of
		// the account are shown on screen.
		//
		// For now, assume that if Facebook is recommending a specific account and providing
		// personal information for that account, that they have verified the credentials
		// sufficiently that we can assume they've picked the right account and we should
		// just proceed.
		err = b.CurrentPage.
			FindDescendant(FilterByAttribute("bk.data.TextSpan", "text", "Continue")).
			FindContainingButton().
			TapButton(ctx, b.CurrentPage.Interpreter)
		if err != nil {
			return nil, fmt.Errorf("tapping continue: %w", err)
		}
		if b.PageTransitionCount > prevPageTransitionCount && b.State == StateSuggestedAccountPage {
			if returnScreen.state != StateEmailPasswordPage || returnStackLen < 0 {
				return nil, b.uninformativeLoginError("suggested_account")
			}
			clear(b.screenStack[returnStackLen:])
			b.screenStack = b.screenStack[:returnStackLen]
			b.setScreen(returnScreen)
			b.pendingIncorrectPassword = false
			b.LastError = b.notConnectedMessage(b.SubmittedUsername)
			step = b.credentialsStep()
		}

	case StateAutoConfOptIn:
		if btn := findAutoConfDeclineButton(b.CurrentPage); btn != nil {
			if err = btn.TapButton(ctx, b.CurrentPage.Interpreter); err != nil {
				return nil, fmt.Errorf("declining Auto-Conf opt-in: %w", err)
			}
		}
		if b.State == StateAutoConfOptIn {
			if err = b.Bridge.CloseScreen(ctx, b.CurrentPage.GetInterpreter(), nil); err != nil {
				return nil, fmt.Errorf("dismissing Auto-Conf opt-in: %w", err)
			}
		}

	default:
		return nil, fmt.Errorf("unexpected state %s", b.State)
	}
	if resetErr := b.passwordResetRequiredError(); resetErr != nil && step == nil {
		log.Warn().Str("state", string(b.State)).Msg("Instagram requires a password reset before the login can finish")
		return nil, resetErr
	}
	if b.State == prevState {
		if step != nil {
			fieldIDs := []string{}
			fieldOptions := []string{}
			if step.UserInputParams != nil {
				for _, field := range step.UserInputParams.Fields {
					fieldIDs = append(fieldIDs, field.ID)
					if field.Type == bridgev2.LoginInputFieldTypeSelect {
						for _, opt := range field.Options {
							fieldOptions = append(fieldOptions, opt.Value)
						}
					}
				}
			}
			if step.CookiesParams != nil {
				for _, field := range step.CookiesParams.Fields {
					fieldIDs = append(fieldIDs, field.ID)
				}
			}
			log.Debug().
				Str("cur_state", string(b.State)).
				Str("step_id", step.StepID).
				Strs("field_ids", fieldIDs).
				Strs("field_options", fieldOptions).
				Msg("Requested user input")
		} else if !b.LastError.IsZero() {
			log.Debug().
				Str("cur_state", string(b.State)).
				Bool("has_last_error", true).
				Msg("Got intra-screen error, remaining in current state")
		} else if b.PageTransitionCount > prevPageTransitionCount || b.CurrentPage != prevPage {
			// This seems to happen sometimes on the CAA page. If we determine that
			// login is never successful after that happens, we can make this an error
			// again.
			log.Debug().Msg("Redirected explicitly back to same page")
		} else {
			return nil, fmt.Errorf("handling %s failed to advance flow", prevState)
		}
	} else {
		b.PreviousState = prevState
		log.Debug().Str("old_state", string(prevState)).Str("new_state", string(b.State)).Msg("Transitioned login step")

		// Ignore LastError, which is only used for signaling an error within the current
		// page and can be ignored once we move to a new page.
		b.LastError = l10n.Message{}
	}
	return step, nil
}

func (b *Browser) CancelLoginStep(ctx context.Context) error {
	if b.State == StateAuthenticationCodePage && b.AuthCodeEntryChosen {
		b.AuthCodeEntryChosen = false
		return nil
	}
	if !b.MFACanGoBack {
		return fmt.Errorf("current login step cannot be cancelled")
	}
	switch b.State {
	case StateCodeEntryPage, StateAuthenticationCodePage, StateBackupCodePage, StateTOTPPage,
		StateSMSPageAfterSend, StateWhatsAppPageAfterSend, StateAFADPageWaiting, StateOAuthPage:
	default:
		return fmt.Errorf("current login step cannot be cancelled")
	}
	return b.tapTryAnotherWay(ctx)
}

func (b *Browser) tapTryAnotherWay(ctx context.Context) error {
	btn := b.CurrentPage.
		FindDescendant(FilterByAttribute("bk.data.TextSpan", "text", "Try another way")).
		FindContainingButton()
	if btn == nil {
		return fmt.Errorf("couldn't find try another way button")
	}
	if err := btn.TapButton(ctx, b.CurrentPage.Interpreter); err != nil {
		return fmt.Errorf("tapping try another way button: %w", err)
	}
	b.MFACanGoBack = false
	return nil
}

const (
	authCodeActionFieldID = "code_action"
	authCodeActionEnter   = "Enter code"
	authCodeActionResend  = "Get a new code"
	authCodeActionAnother = "Try another way"
)

func (b *Browser) handleAuthenticationCodeOptions(
	ctx context.Context,
	userInput map[string]string,
) (step *bridgev2.LoginStep, handled bool, err error) {
	if b.AuthCodeEntryChosen {
		return nil, false, nil
	}
	findButton := func(label string) *BloksTreeComponent {
		return b.CurrentPage.FindDescendant(FilterByAttribute("bk.data.TextSpan", "text", label)).FindContainingButton()
	}
	resend, another := findButton(authCodeActionResend), findButton(authCodeActionAnother)
	if resend == nil && another == nil {
		return nil, false, nil
	}
	log := zerolog.Ctx(ctx)
	switch choice := userInput[authCodeActionFieldID]; {
	case choice == "":
		options := []bridgev2.LoginInputOption{{Value: authCodeActionEnter, Label: msgFieldCodeActionOptionEnter.Message()}}
		if resend != nil {
			options = append(options, bridgev2.LoginInputOption{Value: authCodeActionResend, Label: msgFieldCodeActionOptionResend.Message()})
		}
		if another != nil {
			options = append(options, bridgev2.LoginInputOption{Value: authCodeActionAnother, Label: msgFieldCodeActionOptionAnother.Message()})
		}
		return &bridgev2.LoginStep{
			Type:         bridgev2.LoginStepTypeUserInput,
			StepID:       b.stepID(authCodeActionFieldID),
			Instructions: b.stepInstructions(authenticationCodeInstructions(b.CurrentPage), b.profile.codeInstruction),
			UserInputParams: &bridgev2.LoginUserInputParams{
				Fields: []bridgev2.LoginInputDataField{{
					ID:           authCodeActionFieldID,
					Name:         msgFieldCodeActionName.Message(),
					Type:         bridgev2.LoginInputFieldTypeSelect,
					DefaultValue: authCodeActionEnter,
					Options:      options,
				}},
			},
		}, true, nil
	case choice == authCodeActionEnter:
		delete(userInput, authCodeActionFieldID)
		b.AuthCodeEntryChosen = true
		return nil, false, nil
	case choice == authCodeActionResend && resend != nil:
		delete(userInput, authCodeActionFieldID)
		actionRPCCountBefore := b.ActionRPCCount
		tapErr := resend.TapButton(ctx, b.CurrentPage.Interpreter)
		if b.State == StateDialog {
			b.AuthCodeEntryChosen = true
			return nil, true, nil
		} else if b.State != StateAuthenticationCodePage {
			return nil, true, nil
		}
		if toast, ok := errors.AsType[ToastError](tapErr); ok {
			log.Warn().Err(tapErr).Msg("Instagram refused to resend the code")
			b.LastError = toastMessage(toast)
		} else if tapErr != nil || b.ActionRPCCount == actionRPCCountBefore {
			log.Warn().Err(tapErr).Msg("Instagram resend code request did not complete")
			b.LastError = msgErrCodeResendFailed.Message()
		} else {
			b.LastError = msgErrCodeResendAccepted.Message()
		}
		b.AuthCodeEntryChosen = true
		return nil, false, nil
	case choice == authCodeActionAnother && another != nil:
		delete(userInput, authCodeActionFieldID)
		b.LastError = msgErrCodeAnotherFailed.Message()
		if err = another.TapButton(ctx, b.CurrentPage.Interpreter); err != nil {
			return nil, true, fmt.Errorf("tapping try another way button: %w", err)
		}
		return nil, true, nil
	default:
		return nil, true, errors.New("invalid verification code option")
	}
}

func authenticationCodeInstructions(page *BloksBundle) string {
	if page == nil {
		return ""
	}
	parts := []string{}
	for _, comp := range page.FindDescendants(FilterByComponent("bk.data.TextSpan")) {
		text := strings.TrimSpace(comp.GetAttribute("text"))
		normalized := strings.ToLower(text)
		switch normalized {
		case "", "continue", strings.ToLower(authCodeActionEnter), strings.ToLower(authCodeActionResend), strings.ToLower(authCodeActionAnother):
			continue
		}
		if strings.HasPrefix(normalized, "check your ") ||
			strings.Contains(normalized, "code") ||
			strings.Contains(normalized, " sent ") {
			parts = appendUniqueString(parts, text)
		}
	}
	return strings.Join(parts, "\n\n")
}

func authenticationConfirmationPageState(page *BloksBundle) BrowserState {
	if page != nil && page.FindDescendant(FilterByComponent("bk.components.TextInput")) != nil {
		if input := page.FindDescendant(FilterByAttribute("bk.components.TextInput", "html_name", "password")); input != nil && input.GetAttribute("type") == "password" {
			return StatePasswordFormPage
		}
		inputs := page.FindDescendants(FilterByComponent("bk.components.TextInput"))
		if len(inputs) == 1 && inputs[0].GetAttribute("type") == "number" &&
			page.FindDescendant(FilterByAttribute("bk.data.TextSpan", "text", "Enter code")) != nil {
			return StateAuthenticationCodePage
		}
		return StateAccountRecoveryPage
	}
	return StateAuthenticationConfirm
}

func findAuthenticationConfirmationButton(page *BloksBundle) (*BloksTreeComponent, int) {
	if page == nil {
		return nil, 0
	}
	var fallback *BloksTreeComponent
	clickableTextCount := 0
	for _, comp := range page.FindDescendants(func(comp *BloksTreeComponent) bool {
		switch comp.ComponentID {
		case "bk.data.TextSpan", "bk.components.AccessibilityExtension":
			return true
		default:
			return false
		}
	}) {
		text := comp.GetAttribute("text")
		if text == "" {
			text = comp.GetAttribute("label")
		}
		button := comp.FindContainingButton()
		if text == "" || button == nil {
			continue
		}
		clickableTextCount++
		normalized := strings.ToLower(strings.Join(strings.Fields(text), " "))
		switch normalized {
		case "continue":
			return button, clickableTextCount
		case "yes, continue", "yes, it's me", "yes, it’s me", "that's me", "that’s me", "this is me", "confirm":
			if fallback == nil {
				fallback = button
			}
		default:
			if strings.HasPrefix(normalized, "continue as ") && fallback == nil {
				fallback = button
			}
		}
	}
	return fallback, clickableTextCount
}

func findAccountSelectionOptions(page *BloksBundle) (map[string]*BloksTreeComponent, []string, int) {
	found := map[string]*BloksTreeComponent{}
	if page == nil {
		return found, nil, 0
	}

	type buttonLabels struct {
		button        *BloksTreeComponent
		text          []string
		accessibility []string
	}
	byButton := map[*BloksTreeComponent]*buttonLabels{}
	buttonOrder := []*BloksTreeComponent{}
	clickableTextCount := 0
	for _, comp := range page.FindDescendants(func(comp *BloksTreeComponent) bool {
		switch comp.ComponentID {
		case "bk.data.TextSpan", "bk.components.AccessibilityExtension", "accessibilityExtension":
			return true
		default:
			return false
		}
	}) {
		label := comp.GetAttribute("text")
		if label == "" {
			label = comp.GetAttribute("label")
		}
		label = strings.TrimSpace(label)
		button := comp.FindContainingButton()
		if label == "" || button == nil {
			continue
		}
		clickableTextCount++
		group := byButton[button]
		if group == nil {
			group = &buttonLabels{button: button}
			byButton[button] = group
			buttonOrder = append(buttonOrder, button)
		}
		if comp.ComponentID == "bk.data.TextSpan" {
			group.text = appendUniqueString(group.text, label)
		} else {
			group.accessibility = appendUniqueString(group.accessibility, label)
		}
	}

	names := []string{}
	for _, button := range buttonOrder {
		group := byButton[button]
		labels := group.text
		if len(labels) == 0 {
			labels = group.accessibility
		}
		accountLabels := []string{}
		for _, label := range labels {
			if !isAccountSelectionAction(label) {
				accountLabels = append(accountLabels, label)
			}
		}
		if len(accountLabels) == 0 {
			continue
		}
		name := strings.Join(accountLabels, " · ")
		uniqueName := name
		for suffix := 2; found[uniqueName] != nil; suffix++ {
			uniqueName = fmt.Sprintf("%s (%d)", name, suffix)
		}
		found[uniqueName] = group.button
		names = append(names, uniqueName)
	}
	return found, names, clickableTextCount
}

func appendUniqueString(values []string, value string) []string {
	for _, current := range values {
		if current == value {
			return values
		}
	}
	return append(values, value)
}

func isAccountSelectionAction(label string) bool {
	normalized := strings.ToLower(strings.Join(strings.Fields(label), " "))
	switch normalized {
	case "select an account", "choose an account", "accounts",
		"continue", "next", "back", "cancel", "remove", "edit",
		"try another way", "forgot password?", "forgotten password?",
		"log into another account", "log in to another account",
		"add account", "add another account", "create new account":
		return true
	default:
		return strings.HasPrefix(normalized, "log in to another account") ||
			strings.HasPrefix(normalized, "log into another account")
	}
}

func findMessengerMFAMethodOptions(
	page *BloksBundle,
	log *zerolog.Logger,
) (map[string]*BloksTreeComponent, []string, int) {
	if page == nil {
		return map[string]*BloksTreeComponent{}, nil, 0
	}
	return page.FindMFAMethods(log)
}

func findMFAMethodOptions(page *BloksBundle) (map[string]*BloksTreeComponent, []string, int) {
	found := map[string]*BloksTreeComponent{}
	if page == nil {
		return found, nil, 0
	}
	methodNames := []string{}
	seenButtons := map[*BloksTreeComponent]bool{}
	unsupportedCount := 0
	for _, span := range page.FindDescendants(FilterByComponent("bk.data.TextSpan")) {
		method := strings.TrimSpace(span.GetAttribute("text"))
		button := span.FindAncestor(func(comp *BloksTreeComponent) bool {
			for _, prop := range []BloksAttributeID{"on_click", "on_touch_down", "on_touch_up"} {
				if comp.Attributes[prop] != nil {
					return true
				}
			}
			return false
		})
		if method == "" || button == nil || seenButtons[button] {
			continue
		}
		isMethod, supported := classifyMFAMethod(method)
		if !isMethod {
			continue
		}
		seenButtons[button] = true
		if !supported {
			unsupportedCount++
			continue
		}
		found[method] = span
		methodNames = append(methodNames, method)
	}
	return found, methodNames, unsupportedCount
}

func (profile browserPlatformProfile) twoStepEntrypointState(page *BloksBundle) BrowserState {
	if page == nil {
		return StateMFALandingPage
	}
	if page.FindDescendant(FilterByComponent("bk.components.TextInput")) != nil {
		for _, span := range page.FindDescendants(FilterByComponent("bk.data.TextSpan")) {
			if state := mfaMethodPageState(span.GetAttribute("text")); state != StateUnknown {
				return state
			}
		}
		return StateCodeEntryPage
	}
	if profile.hasMFAMethodsOnLanding(page) {
		return StateChooseMFAPage
	} else if isPasskeyPrompt(page) {
		return StatePasskeyPage
	}
	return StateMFALandingPage
}

func mfaMethodPageState(label string) BrowserState {
	label = strings.ToLower(strings.Join(strings.Fields(label), " "))
	switch {
	case strings.Contains(label, "authentication app"),
		strings.Contains(label, "authenticator app"),
		strings.Contains(label, "six-digit"),
		strings.Contains(label, "6-digit"):
		return StateTOTPPage
	case strings.Contains(label, "backup code"):
		return StateBackupCodePage
	case strings.Contains(label, "whatsapp"):
		return StateWhatsAppPage
	case strings.Contains(label, "text message"),
		strings.Contains(label, "sms"):
		return StateSMSPage
	}
	return StateUnknown
}

func toastMessage(toast ToastError) l10n.Message {
	return l10n.Unlocalized(strings.TrimSuffix(toast.Error(), "."))
}

func hasTryAnotherWay(page *BloksBundle) bool {
	if page == nil {
		return false
	}
	return page.FindDescendant(FilterByAttribute("bk.data.TextSpan", "text", "Try another way")).FindContainingButton() != nil
}

func findAFADNotification(page *BloksBundle) *BloksTreeComponent {
	if page == nil {
		return nil
	}
	notif := page.FindDescendant(FilterByAttributePrefix(
		"bk.data.TextSpan", "text",
		"We sent a",
		"Open the notification",
		"You need to sign in on",
	))
	if notif == nil {
		notif = page.FindDescendant(FilterByAttributePrefix("bk.data.TextSpan", "text", "Check your notifications"))
	}
	return notif
}

func isPasskeyPrompt(page *BloksBundle) bool {
	return page.FindDescendant(func(comp *BloksTreeComponent) bool {
		return comp.ComponentID == "bk.data.TextSpan" &&
			strings.Contains(strings.ToLower(comp.GetAttribute("text")), "passkey")
	}) != nil
}

func classifyMFAMethod(label string) (isMethod, supported bool) {
	normalized := strings.ToLower(strings.Join(strings.Fields(label), " "))
	switch {
	case strings.Contains(normalized, "google"), strings.Contains(normalized, "passkey"):
		return true, false
	case strings.Contains(normalized, "authentication app"),
		strings.Contains(normalized, "authenticator app"),
		strings.Contains(normalized, "text message"),
		strings.Contains(normalized, "sms"),
		strings.Contains(normalized, "backup code"),
		strings.Contains(normalized, "whatsapp"),
		strings.Contains(normalized, "another device"),
		strings.Contains(normalized, "notification"),
		normalized == "email",
		strings.Contains(normalized, "email code"):
		return true, true
	default:
		return false, false
	}
}

func (b *Browser) globalConsistencyString(key string) string {
	if b.CurrentPage == nil || b.CurrentPage.Interpreter == nil {
		return ""
	}
	interp := b.CurrentPage.Interpreter
	for _, vars := range []map[BloksVariableID]*BloksScriptLiteral{interp.GlobalVars, interp.LocalVars} {
		if val := vars[BloksVariableID(key)]; val != nil {
			if str, ok := val.Value().(string); ok {
				return str
			}
		}
	}
	findInPage := func(page *BloksBundle) (string, bool) {
		if page == nil {
			return "", false
		}
		for _, item := range page.Layout.Payload.Variables {
			if item.Info.Name != key {
				continue
			}
			for _, vars := range []map[BloksVariableID]*BloksScriptLiteral{interp.GlobalVars, interp.LocalVars} {
				if val := vars[BloksVariableID(item.ID)]; val != nil {
					if str, ok := val.Value().(string); ok {
						return str, true
					}
				}
			}
		}
		return "", false
	}
	if val, ok := findInPage(b.CurrentPage); ok {
		return val
	}
	for i := len(b.screenStack) - 1; i >= 0; i-- {
		if val, ok := findInPage(b.screenStack[i].page); ok {
			return val
		}
	}
	return ""
}

func (b *Browser) continueThirdPartyOAuth(ctx context.Context, contextData string) error {
	payload, err := json.Marshal(map[string]any{
		"server_params": map[string]any{
			"device_id": b.Bridge.DeviceID,
		},
		"client_input_params": map[string]any{
			"context_data": contextData,
			"aac":          b.globalConsistencyString("CAA_ACCOUNT_ACCESS_CONTEXT:aac"),
		},
	})
	if err != nil {
		return fmt.Errorf("marshaling continue_async params: %w", err)
	}
	action, err := b.Bridge.DoActionRPC(
		ctx,
		"com.bloks.www.ap.two_step_verification.continue_async",
		map[string]string{"params": string(payload)},
		b.CurrentPage.GetInterpreter(),
	)
	if err != nil {
		return err
	}
	_, err = b.CurrentPage.Interpreter.Evaluate(ctx, action)
	return err
}
