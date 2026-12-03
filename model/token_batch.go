package model

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 代理批量管理令牌：批量创建、按 key / 名称定位、批量启停、批量加额度。
// 「已分配未用额度」= 用户名下所有有限额度令牌的剩余额度之和，用于防止代理超卖：
// 令牌额度只是消费上限，并不预占钱包，所有令牌最终都从同一个钱包扣费。

// ErrTokenQuotaOverWallet 批量加额度后已分配未用额度会超过钱包余额
var ErrTokenQuotaOverWallet = errors.New("token quota over wallet balance")

// TokenQuotaSummary 用户钱包与令牌额度分配情况
type TokenQuotaSummary struct {
	WalletQuota    int   `json:"wallet_quota"`
	AllocatedQuota int64 `json:"allocated_quota"`
	UnlimitedCount int64 `json:"unlimited_count"`
}

// sumAllocatedTokenQuota 统计已分配未用额度。已禁用、已过期的令牌也计入：
// 它们改回启用或延长有效期后仍能消费，不计入就能「先禁用再加额度」绕过封顶。
func sumAllocatedTokenQuota(tx *gorm.DB, userId int) (int64, error) {
	var allocated int64
	err := tx.Model(&Token{}).
		Where("user_id = ? AND unlimited_quota = ? AND remain_quota > 0", userId, false).
		Select("COALESCE(SUM(remain_quota), 0)").
		Scan(&allocated).Error
	return allocated, err
}

// GetUserTokenQuotaSummary 返回钱包余额、已分配未用额度与无限额度令牌数量
func GetUserTokenQuotaSummary(userId int) (*TokenQuotaSummary, error) {
	wallet, err := GetUserQuota(userId, false)
	if err != nil {
		return nil, err
	}
	allocated, err := sumAllocatedTokenQuota(DB, userId)
	if err != nil {
		return nil, err
	}
	var unlimited int64
	if err := DB.Model(&Token{}).Where("user_id = ? AND unlimited_quota = ?", userId, true).Count(&unlimited).Error; err != nil {
		return nil, err
	}
	return &TokenQuotaSummary{WalletQuota: wallet, AllocatedQuota: allocated, UnlimitedCount: unlimited}, nil
}

// InsertTokens 在一个事务里写入一批令牌，任意一个失败则整批回滚
func InsertTokens(tokens []*Token) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		for _, token := range tokens {
			if err := tx.Create(token).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// FindUserTokensByKeysOrNames 在用户自己的令牌里按完整 key（不含 sk- 前缀）或名称精确查找
func FindUserTokensByKeysOrNames(userId int, keys []string, names []string) ([]*Token, error) {
	var tokens []*Token
	if len(keys) == 0 && len(names) == 0 {
		return tokens, nil
	}
	// key 是保留字，交给 GORM 的 clause 按方言加引号
	keyValues := make([]interface{}, 0, len(keys))
	for _, key := range keys {
		keyValues = append(keyValues, key)
	}
	keyIn := clause.IN{Column: clause.Column{Name: "key"}, Values: keyValues}
	query := DB.Where("user_id = ?", userId)
	switch {
	case len(keys) > 0 && len(names) > 0:
		query = query.Where(DB.Where(keyIn).Or("name IN ?", names))
	case len(keys) > 0:
		query = query.Where(keyIn)
	default:
		query = query.Where("name IN ?", names)
	}
	err := query.Order("id desc").Find(&tokens).Error
	return tokens, err
}

// BatchUpdateTokensStatus 批量启用 / 禁用用户自己的令牌，返回实际变更的令牌。
// 启用时跳过已过期、额度已用尽的令牌（与单个启用的校验一致），它们需要先改有效期或加额度。
func BatchUpdateTokensStatus(userId int, ids []int, status int) ([]Token, error) {
	if status != common.TokenStatusEnabled && status != common.TokenStatusDisabled {
		return nil, errors.New("invalid token status")
	}
	var changed []Token
	err := DB.Transaction(func(tx *gorm.DB) error {
		var tokens []Token
		if err := tx.Select("id", "key", "status", "expired_time", "remain_quota", "unlimited_quota").
			Where("user_id = ? AND id IN ?", userId, ids).Find(&tokens).Error; err != nil {
			return err
		}
		now := common.GetTimestamp()
		changeIds := make([]int, 0, len(tokens))
		for _, t := range tokens {
			if t.Status == status {
				continue
			}
			if status == common.TokenStatusEnabled {
				if t.ExpiredTime != -1 && t.ExpiredTime < now {
					continue
				}
				if !t.UnlimitedQuota && t.RemainQuota <= 0 {
					continue
				}
			}
			changeIds = append(changeIds, t.Id)
			changed = append(changed, t)
		}
		if len(changeIds) == 0 {
			return nil
		}
		return tx.Model(&Token{}).Where("user_id = ? AND id IN ?", userId, changeIds).Update("status", status).Error
	})
	if err != nil {
		return nil, err
	}
	// 同步清缓存，接口返回时变更已对后续请求生效
	if cacheErr := invalidateTokensCache(changed); cacheErr != nil {
		common.SysLog("failed to invalidate token cache after batch status update: " + cacheErr.Error())
	}
	return changed, nil
}

// BatchAddTokensQuota 给用户自己的一批有限额度令牌各加 addQuota，无限额度令牌跳过。
// 加完后已分配未用额度不得超过钱包余额，否则整批拒绝并返回 ErrTokenQuotaOverWallet 与当前额度情况。
// 用累加而不是覆盖写剩余额度，批量写库模式下尚未落库的消费增量不会被冲掉。
func BatchAddTokensQuota(userId int, ids []int, addQuota int) ([]Token, *TokenQuotaSummary, error) {
	if addQuota <= 0 {
		return nil, nil, errors.New("addQuota must be positive")
	}
	var changed []Token
	summary := &TokenQuotaSummary{}
	err := DB.Transaction(func(tx *gorm.DB) error {
		// 锁住用户行，让同一用户的并发加额度串行执行，封顶检查不会被并发绕过
		var wallet int
		if err := lockForUpdate(tx.Model(&User{})).Where("id = ?", userId).Select("quota").Find(&wallet).Error; err != nil {
			return err
		}
		// 批量写库模式下数据库里的钱包余额会滞后，Redis 实时值更小时以它为准
		if common.RedisEnabled {
			if cached, err := getUserQuotaCache(userId); err == nil && cached < wallet {
				wallet = cached
			}
		}
		summary.WalletQuota = wallet

		allocated, err := sumAllocatedTokenQuota(tx, userId)
		if err != nil {
			return err
		}
		summary.AllocatedQuota = allocated

		var tokens []Token
		if err := tx.Select("id", "key").
			Where("user_id = ? AND id IN ? AND unlimited_quota = ?", userId, ids, false).
			Find(&tokens).Error; err != nil {
			return err
		}
		if len(tokens) == 0 {
			return nil
		}
		total := int64(addQuota) * int64(len(tokens))
		if allocated+total > int64(wallet) {
			return ErrTokenQuotaOverWallet
		}

		changeIds := make([]int, 0, len(tokens))
		for _, t := range tokens {
			changeIds = append(changeIds, t.Id)
		}
		if err := tx.Model(&Token{}).Where("id IN ?", changeIds).
			Update("remain_quota", gorm.Expr("remain_quota + ?", addQuota)).Error; err != nil {
			return err
		}
		// 因额度用尽被标记的令牌，加额度后恢复可用
		if err := tx.Model(&Token{}).
			Where("id IN ? AND status = ? AND remain_quota > 0", changeIds, common.TokenStatusExhausted).
			Update("status", common.TokenStatusEnabled).Error; err != nil {
			return err
		}
		changed = tokens
		summary.AllocatedQuota = allocated + total
		return nil
	})
	if err != nil {
		return nil, summary, err
	}
	if cacheErr := invalidateTokensCache(changed); cacheErr != nil {
		common.SysLog("failed to invalidate token cache after batch quota add: " + cacheErr.Error())
	}
	return changed, summary, nil
}
