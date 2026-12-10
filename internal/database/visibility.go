package database

import (
	"context"

	"github.com/UnlockedLabs/unlocked-contracts/users"
	"github.com/UnlockedLabs/unlocked-open-content/internal/models"
	"gorm.io/gorm/clause"
)

func (db *DB) getContentFacilityVisibility(args *models.QueryContext, contentID, providerID uint) ([]models.ContentFacilityVisibility, error) {
	visibilities := make([]models.ContentFacilityVisibility, 0, 12)
	if err := db.WithContext(args.Ctx).Table("facilities f").
		Select(`f.id AS facility_id, f.name AS facility_name,
			COALESCE(fvs.visibility_status, false) AS visibility_status`).
		Joins(`LEFT JOIN facility_visibility_statuses fvs ON fvs.facility_id = f.id
			AND fvs.content_id = ? AND fvs.open_content_provider_id = ?`,
			contentID, providerID).
		Where("f.deleted_at IS NULL AND f.location_type = ?", users.Institution).
		Order("f.name asc").
		Scan(&visibilities).Error; err != nil {
		return nil, newGetRecordsDBError(err, "facility_visibility_statuses")
	}
	return visibilities, nil
}

// CountInstitutions is how many of ids are institutions that aren't deleted.
func (db *DB) CountInstitutions(ctx context.Context, ids []uint) (int64, error) {
	var count int64
	if err := db.WithContext(ctx).Table("facilities").
		Where("id IN ? AND location_type = ? AND deleted_at IS NULL", ids, users.Institution).
		Count(&count).Error; err != nil {
		return 0, newGetRecordsDBError(err, "facilities")
	}
	return count, nil
}

func (db *DB) UpsertFacilityVisibilityStatuses(args *models.QueryContext, statuses []models.FacilityVisibilityStatus, visible bool) error {
	if len(statuses) == 0 {
		return nil
	}
	updateMap := map[string]any{"visibility_status": visible}
	if args.UserID != 0 {
		updateMap["update_user_id"] = args.UserID
	}
	if err := db.WithContext(args.Ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "facility_id"}, {Name: "open_content_provider_id"}, {Name: "content_id"}},
		DoUpdates: clause.Assignments(updateMap),
	}).Create(&statuses).Error; err != nil {
		return newUpdateDBError(err, "facility_visibility_statuses")
	}
	return nil
}

// SQL fragment computing how many institutions have this row visible.
func visibleFacilityCountSubquery(table string) string {
	return `(
		SELECT COUNT(*)
		FROM facility_visibility_statuses v
		JOIN facilities fac ON fac.id = v.facility_id AND fac.deleted_at IS NULL
			AND fac.location_type = '` + string(users.Institution) + `'
		WHERE v.content_id = ` + table + `.id
			AND v.open_content_provider_id = ` + table + `.open_content_provider_id
			AND v.visibility_status = true
	) AS visible_facility_count`
}
