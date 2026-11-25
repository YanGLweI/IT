package handlers

import (
	"fmt"
	"net/http"
	"sort"
	"time"

	"it-platform-server/database"
	"it-platform-server/models"

	"github.com/gin-gonic/gin"
)

// RegionStat 区域统计
type RegionStat struct {
	RegionName string `json:"region_name"`
	Count      int64  `json:"count"`
}

// OSStat 操作系统统计
type OSStat struct {
	OSType string `json:"os_type"`
	Count  int64  `json:"count"`
}

// VulnTrendItem 漏洞趋势数据点（按月或季度）
type VulnTrendItem struct {
	Year          int    `json:"year"`
	Quarter       int    `json:"quarter,omitempty"`
	Month         int    `json:"month,omitempty"`
	PeriodType    string `json:"period_type"`
	PeriodLabel   string `json:"period_label"`
	CriticalCount int    `json:"critical_count"`
	HighCount     int    `json:"high_count"`
	MediumCount   int    `json:"medium_count"`
}

// TrendStat 操作日志趋势
type TrendStat struct {
	Date  string `json:"date"`
	Count int64  `json:"count"`
}

// SoftwareUpdateStat 软件更新状态统计
type SoftwareUpdateStat struct {
	NeedUpdate bool  `json:"need_update"`
	Count      int64 `json:"count"`
}

func vulnerabilityTrendCutoff(now time.Time) (int, string) {
	currentQuarter := (int(now.Month())-1)/3 + 1
	cutoffQuarter := now.Year()*4 + currentQuarter - 7
	cutoffDate := time.Date(now.Year(), time.Month((currentQuarter-1)*3+1), 1, 0, 0, 0, 0, now.Location()).AddDate(0, -21, 0).Format("2006-01-02")
	return cutoffQuarter, cutoffDate
}

func sortVulnerabilityTrends(items []VulnTrendItem) {
	periodKey := func(item VulnTrendItem) int {
		if item.PeriodType == "monthly" {
			return item.Year*12 + item.Month
		}
		return item.Year*12 + item.Quarter*3
	}
	sort.SliceStable(items, func(i, j int) bool {
		if periodKey(items[i]) == periodKey(items[j]) {
			return items[i].PeriodType == "monthly"
		}
		return periodKey(items[i]) < periodKey(items[j])
	})
}

// DashboardSummary 看板统计
func DashboardSummary(c *gin.Context) {
	db := database.GetDB()

	// 总资产数
	var totalAssets int64
	db.Model(&models.Asset{}).Count(&totalAssets)

	// 总区域数
	var totalRegions int64
	db.Model(&models.Region{}).Count(&totalRegions)

	// SFTP账号数
	var totalSftpAccounts int64
	db.Model(&models.SftpAccount{}).Count(&totalSftpAccounts)

	// 用户/岗位数
	var totalUserPermissions int64
	db.Model(&models.UserPermission{}).Count(&totalUserPermissions)

	// 需更新软件数
	var needUpdateSoftware int64
	db.Model(&models.ApprovedSoftware{}).Where("need_update = ?", true).Count(&needUpdateSoftware)

	// 本月操作次数
	var monthlyOpCount int64
	now := time.Now()
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	db.Model(&models.OperationLog{}).Where("created_at >= ?", monthStart).Count(&monthlyOpCount)

	// 备份资产数（去重的备份源资产）
	var backupAssets int64
	db.Table("backup_records").
		Where("deleted_at IS NULL").
		Select("COUNT(DISTINCT backup_source_asset_id)").
		Scan(&backupAssets)

	// 未修复漏洞总数
	var totalUnfixedVulns int64
	db.Table("vulnerability_scans").
		Where("status = ? AND deleted_at IS NULL", "unfixed").
		Select("COALESCE(SUM(critical_count),0) + COALESCE(SUM(high_count),0) + COALESCE(SUM(medium_count),0)").
		Scan(&totalUnfixedVulns)

	// 区域资产统计
	var regionStats []RegionStat
	db.Model(&models.Asset{}).
		Select("regions.name as region_name, count(assets.id) as count").
		Joins("LEFT JOIN regions ON assets.region_id = regions.id").
		Group("regions.name").
		Scan(&regionStats)

	// 操作系统统计
	var osStats []OSStat
	db.Model(&models.Asset{}).
		Select("os_types.name as os_type, count(assets.id) as count").
		Joins("LEFT JOIN os_types ON assets.os_type_id = os_types.id").
		Group("os_types.name").
		Scan(&osStats)

	// 漏洞趋势（最近8个季度，按月和季度分别聚合）
	cutoffQ, cutoffDate := vulnerabilityTrendCutoff(now)

	var quarterlyTrend []VulnTrendItem
	db.Model(&models.VulnerabilityScan{}).
		Select("year, quarter, SUM(critical_count) as critical_count, SUM(high_count) as high_count, SUM(medium_count) as medium_count").
		Where("deleted_at IS NULL AND quarter BETWEEN 1 AND 4 AND (year * 4 + quarter) >= ?", cutoffQ).
		Group("year, quarter").
		Scan(&quarterlyTrend)

	var monthlyTrend []VulnTrendItem
	db.Model(&models.VulnerabilityScan{}).
		Select("year, MONTH(STR_TO_DATE(report_date, '%Y-%m-%d')) as month, SUM(critical_count) as critical_count, SUM(high_count) as high_count, SUM(medium_count) as medium_count").
		Where("deleted_at IS NULL AND quarter = 0 AND STR_TO_DATE(report_date, '%Y-%m-%d') IS NOT NULL AND report_date >= ?", cutoffDate).
		Group("year, MONTH(STR_TO_DATE(report_date, '%Y-%m-%d'))").
		Scan(&monthlyTrend)

	for i := range quarterlyTrend {
		quarterlyTrend[i].PeriodType = "quarterly"
		quarterlyTrend[i].PeriodLabel = fmt.Sprintf("%d Q%d", quarterlyTrend[i].Year, quarterlyTrend[i].Quarter)
	}
	for i := range monthlyTrend {
		monthlyTrend[i].PeriodType = "monthly"
		monthlyTrend[i].PeriodLabel = fmt.Sprintf("%d %d月", monthlyTrend[i].Year, monthlyTrend[i].Month)
	}

	vulnTrend := append(quarterlyTrend, monthlyTrend...)
	sortVulnerabilityTrends(vulnTrend)

	// 近30天操作日志趋势
	var trendStats []TrendStat
	thirtyDaysAgo := now.AddDate(0, 0, -29)
	db.Model(&models.OperationLog{}).
		Select("DATE_FORMAT(created_at, '%Y-%m-%d') as date, count(*) as count").
		Where("created_at >= ?", thirtyDaysAgo).
		Group("DATE_FORMAT(created_at, '%Y-%m-%d')").
		Order("date ASC").
		Scan(&trendStats)

	// 软件更新状态
	var softwareUpdateStats []SoftwareUpdateStat
	db.Model(&models.ApprovedSoftware{}).
		Select("need_update, count(*) as count").
		Group("need_update").
		Scan(&softwareUpdateStats)

	c.JSON(http.StatusOK, gin.H{
		"code": 200,
		"data": gin.H{
			"total_assets":           totalAssets,
			"total_regions":          totalRegions,
			"total_sftp_accounts":    totalSftpAccounts,
			"total_user_permissions": totalUserPermissions,
			"need_update_software":   needUpdateSoftware,
			"monthly_op_count":       monthlyOpCount,
			"total_unfixed_vulns":    totalUnfixedVulns,
			"backup_assets":          backupAssets,
			"region_stats":           regionStats,
			"os_stats":               osStats,
			"vuln_trend":             vulnTrend,
			"trend_stats":            trendStats,
			"software_update_stats":  softwareUpdateStats,
		},
	})
}
