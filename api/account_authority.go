package api

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode"

	"nofx/logger"
	"nofx/manager"
	"nofx/store"
	"nofx/trader"

	"github.com/gin-gonic/gin"
)

// accountBusyMessage names the occupant only when the caller may see it. A
// cross-user or cross-process holder is reported as "in use" and nothing else.
func accountBusyMessage(lang, occupantName string) string {
	if occupantName != "" {
		if lang == "en" {
			return fmt.Sprintf("This account is currently run autonomously by %q. Only one trader may run on an account at a time.", occupantName)
		}
		return fmt.Sprintf("这个交易所账户当前由「%s」自主运行，同一账户同时只能有一名交易员运行。", occupantName)
	}
	if lang == "en" {
		return "This account is currently in use and cannot be started right now."
	}
	return "这个交易所账户当前已被占用，暂时不能启动。"
}

func accountIdentityUnverifiedMessage(lang string) string {
	if lang == "en" {
		return "The exchange could not confirm which account this credential controls, so autonomous trading was not granted. Check the key's permissions and try again."
	}
	return "暂时无法通过交易所确认这个账户的真实身份，没有授予自主运行资格。请检查密钥权限后重试。"
}

func accountIdentityUnsupportedMessage(lang string) string {
	if lang == "en" {
		return "This exchange's adapter cannot yet prove its real account identity, so this trader cannot run autonomously."
	}
	return "这个交易所的适配器暂不支持核验真实账户身份，这个机器人不能自主运行。"
}

func accountLockUnavailableMessage(lang string) string {
	if lang == "en" {
		return "The account execution lock directory is unavailable. Start was refused so one account can never be run twice. Ask the operator to check the lock directory."
	}
	return "账户运行锁目录不可用。为避免同一账户被重复运行，已拒绝启动。请联系管理员检查锁目录。"
}

func accountHandoffRequiredMessage(lang, ownerDeployment string) string {
	owner := cleanOwnerDeploymentDisplay(ownerDeployment)
	if owner != "" {
		if lang == "en" {
			return fmt.Sprintf("This exchange account belongs to or has been handed off to environment %q. Start it in that environment, or complete an explicit cross-environment handoff first. Nothing was started.", owner)
		}
		return fmt.Sprintf("该交易所账户当前归属或已交接至环境「%s」，本环境不能启动它。请前往该环境启动，或先在该环境停止相关交易员并完成显式跨环境交接；本次未启动任何交易员。", owner)
	}
	if lang == "en" {
		return "This exchange account is assigned to another environment and cannot be started here. Stop its traders there and complete an explicit cross-environment handoff before starting here. Nothing was started."
	}
	return "该交易所账户当前归属另一个运行环境，本环境不能启动它。请先由归属环境停止相关交易员并完成显式跨环境交接后再启动；本次未启动任何交易员。"
}

// cleanOwnerDeploymentDisplay strips control runes (never newlines/ANSI into UI)
// and caps display length so the not-started note stays well within 240 runes.
func cleanOwnerDeploymentDisplay(raw string) string {
	filtered := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.TrimSpace(raw))
	runes := []rune(filtered)
	if len(runes) > 64 {
		runes = runes[:64]
	}
	return string(runes)
}

func accountStateUnavailableMessage(lang string) string {
	if lang == "en" {
		return "The account state could not be checked right now, so autonomous trading was not granted. Try again later."
	}
	return "暂时无法核对账户状态，没有授予自主运行资格。请稍后重试。"
}

// writeExecutionError turns an authority refusal into its HTTP response. Only
// ACCOUNT_BUSY names an occupant, and only for the same user.
func (s *Server) writeExecutionError(c *gin.Context, traderName string, err error) {
	var execErr *manager.ExecutionError
	if !errors.As(err, &execErr) {
		SafeInternalError(c, "Acquire account execution", err)
		return
	}
	lang := requestLanguage(c)
	switch execErr.Code {
	case manager.ExecutionBusy:
		logger.Warnf("[API Error] trader %s: account busy: %v", traderName, execErr.Err)
		body := gin.H{"error": accountBusyMessage(lang, ""), "code": execErr.Code, "error_key": execErr.Code}
		if execErr.Occupant != nil {
			name := s.occupantName(execErr.Occupant.TraderID)
			body["error"] = accountBusyMessage(lang, name)
			body["occupant"] = gin.H{"trader_id": execErr.Occupant.TraderID, "trader_name": name}
		}
		c.JSON(http.StatusConflict, body)
	case manager.ExecutionIdentityUnverified:
		logger.Warnf("[API Error] trader %s: account identity unverified: %v", traderName, execErr.Err)
		SafeBadRequestWithDetails(c, accountIdentityUnverifiedMessage(lang), "trader.start.account_identity_unverified",
			mapStringPairs("trader_name", traderName))
	case manager.ExecutionIdentityUnsupported:
		SafeBadRequestWithDetails(c, accountIdentityUnsupportedMessage(lang), "trader.start.account_identity_unsupported",
			mapStringPairs("trader_name", traderName))
	case manager.ExecutionLockUnavailable:
		logger.Errorf("[API Error] trader %s: %v", traderName, execErr)
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error": accountLockUnavailableMessage(lang), "code": execErr.Code, "error_key": execErr.Code,
		})
	case manager.ExecutionStateUnavailable:
		logger.Errorf("[API Error] trader %s: %v", traderName, execErr)
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error": accountStateUnavailableMessage(lang), "code": execErr.Code, "error_key": execErr.Code,
		})
	case manager.ExecutionHandoffRequired:
		logger.Warnf("[API Error] trader %s: account handoff required: %v", traderName, execErr.Err)
		c.JSON(http.StatusConflict, gin.H{
			"error": accountHandoffRequiredMessage(lang, execErr.OwnerDeployment), "code": execErr.Code, "error_key": execErr.Code,
		})
	case manager.ExecutionHandoverRequired:
		logger.Warnf("[API Error] trader %s: handover required: %v", traderName, execErr.Err)
		c.JSON(http.StatusConflict, gin.H{
			"error":              "Open positions require handover review before starting",
			"code":               execErr.Code,
			"error_key":          execErr.Code,
			"decisions_required": true,
		})
	default:
		SafeInternalError(c, "Acquire account execution", execErr)
	}
}

func (s *Server) occupantName(traderID string) string {
	row, err := s.store.Trader().GetByID(traderID)
	if err != nil || row == nil {
		return ""
	}
	return row.Name
}

// bindIdentity proves and records the real account behind an exchange
// configuration when a trader is bound to it. A failure never blocks the
// binding; start refuses an identity it cannot prove.
func (s *Server) bindIdentity(c *gin.Context, ex *store.Exchange, adapter trader.Trader) string {
	_, err := s.traderManager.VerifyAndBindAccount(c.Request.Context(), s.store, ex, adapter)
	if err == nil {
		return ""
	}
	var execErr *manager.ExecutionError
	if errors.As(err, &execErr) && execErr.Code == manager.ExecutionIdentityUnsupported {
		return accountIdentityUnsupportedMessage(requestLanguage(c))
	}
	logger.Warnf("⚠️ Exchange %s: account identity not bound: %v", ex.ID, err)
	return ""
}
