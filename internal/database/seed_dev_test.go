package database

import (
	"fmt"
	"testing"
	"time"

	"github.com/UnlockedLabs/unlocked-open-content/internal/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The sample data is for core's residents only, every row points at content
// that exists, the default helpful links show at every institution, and a link
// an admin added stays where they showed it.
func TestSeedDev(t *testing.T) {
	db := newTestDB(t)
	require.NoError(t, db.Exec(`CREATE TABLE users (id INTEGER PRIMARY KEY, username TEXT NOT NULL, role TEXT NOT NULL, facility_id INTEGER, deleted_at DATETIME)`).Error)
	require.NoError(t, db.Exec(`CREATE TABLE facilities (id INTEGER PRIMARY KEY, name TEXT NOT NULL, location_type TEXT NOT NULL DEFAULT 'I', deleted_at DATETIME)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO facilities (id, name, location_type, deleted_at) VALUES
		(1, 'Central Office', 'A', NULL), (2, 'BCF', 'I', NULL), (3, 'Potosi', 'I', NULL), (4, 'Closed', 'I', CURRENT_TIMESTAMP)`).Error)

	require.NoError(t, db.Create(&models.OpenContentProvider{Title: models.StringPtr(models.Youtube), Url: models.YoutubeApi}).Error)
	require.ErrorContains(t, seedDev(t.Context(), db.DB, time.Now()), "run core's seeder first")
	var count int64
	require.NoError(t, db.Model(&models.Video{}).Count(&count).Error)
	require.Zero(t, count, "a failed run adds nothing")

	require.NoError(t, db.Exec(`INSERT INTO users (id, username, role, facility_id) VALUES
		(1, 'admin', 'system_admin', 1), (2, 'jdoe', 'student', 2), (3, 'gone', 'student', 2), (99999, 'system_batch', 'system_admin', 1)`).Error)
	require.NoError(t, db.Exec(`UPDATE users SET deleted_at = CURRENT_TIMESTAMP WHERE id = 3`).Error)
	require.NoError(t, db.Create(&models.Library{OpenContentProviderID: 1, ExternalID: models.StringPtr("lib-1"), Title: "Algebra", Url: "/content/algebra"}).Error)
	links := []models.HelpfulLink{
		{Title: "Unlocked Labs", Url: "https://unlockedlabs.org", OpenContentProviderID: 1},
		{Title: "Google", Url: "https://www.google.com", OpenContentProviderID: 1},
	}
	require.NoError(t, db.Create(&links).Error)
	custom := models.HelpfulLink{Title: "Job Board", Url: "https://jobs.example.com", OpenContentProviderID: 1}
	require.NoError(t, db.Create(&custom).Error)
	require.NoError(t, db.Create(&models.FacilityVisibilityStatus{FacilityID: 1, OpenContentProviderID: 1, ContentID: links[0].ID, VisibilityStatus: true}).Error)
	require.NoError(t, db.Create(&models.FacilityVisibilityStatus{FacilityID: 3, OpenContentProviderID: 1, ContentID: links[1].ID, VisibilityStatus: false}).Error)
	require.NoError(t, db.Create(&models.FacilityVisibilityStatus{FacilityID: 3, OpenContentProviderID: 1, ContentID: custom.ID, VisibilityStatus: true}).Error)

	// A failure partway through adds nothing.
	require.NoError(t, db.Migrator().RenameTable("open_content_favorites", "favorites_away"))
	require.Error(t, seedDev(t.Context(), db.DB, time.Now()))
	require.NoError(t, db.Model(&models.Video{}).Count(&count).Error)
	require.Zero(t, count, "a failed run adds nothing")
	require.NoError(t, db.Migrator().RenameTable("favorites_away", "open_content_favorites"))

	require.NoError(t, seedDev(t.Context(), db.DB, time.Now()))

	var videos []models.Video
	require.NoError(t, db.Find(&videos).Error)
	assert.Len(t, videos, 25)
	for _, v := range videos {
		require.NotNil(t, v.CreateUserID)
		assert.Equal(t, uint(99999), *v.CreateUserID, "made by system_batch")
	}

	var urls []models.OpenContentUrl
	require.NoError(t, db.Find(&urls).Error)
	assert.Len(t, urls, 26, "one per video and library")
	for _, v := range videos {
		assert.NotNil(t, urlID(urls, fmt.Sprintf("/api/proxy/videos/%d", v.ID)), "video %d has its url", v.ID)
	}
	assert.NotNil(t, urlID(urls, "/api/proxy/libraries/1/"))

	var favorites []models.OpenContentFavorite
	require.NoError(t, db.Find(&favorites).Error)
	assert.GreaterOrEqual(t, len(favorites), 3)
	for _, f := range favorites {
		assert.Equal(t, uint(2), f.UserID, "residents only")
	}

	shown := func(facilityID, linkID uint) *bool {
		var v models.FacilityVisibilityStatus
		if err := db.Where("facility_id = ? AND content_id = ?", facilityID, linkID).Take(&v).Error; err != nil {
			return nil
		}
		return &v.VisibilityStatus
	}
	for _, link := range links {
		if assert.NotNil(t, shown(2, link.ID), "BCF has %s", link.Title) {
			assert.True(t, *shown(2, link.ID), "BCF shows %s", link.Title)
		}
		assert.Nil(t, shown(4, link.ID), "a deleted institution gets nothing")
	}
	assert.True(t, *shown(3, links[0].ID), "Potosi shows Unlocked Labs")
	assert.False(t, *shown(3, links[1].ID), "Potosi keeps its own setting")
	assert.Nil(t, shown(1, links[1].ID), "Central Office isn't an institution")
	assert.Nil(t, shown(2, custom.ID), "BCF doesn't get the link shown only at Potosi")
	assert.True(t, *shown(3, custom.ID), "Potosi keeps showing it")

	var activity []models.OpenContentActivity
	require.NoError(t, db.Find(&activity).Error)
	for _, a := range activity {
		assert.Equal(t, uint(2), a.UserID, "residents only")
		assert.Equal(t, uint(2), a.FacilityID, "at the resident's facility")
		assert.True(t, a.StopTS.After(a.RequestTS) || a.StopTS.Equal(a.RequestTS))
	}
}
