package hls

import (
    "videostream/internal/logging"
    "os"
    "os/exec"
    "path/filepath"
    "strconv"
    "time"
)

// returns true if the given directory contains no files or subdirectories.
func dirIsEmpty(path string) (bool, error) {
    entries, err := os.ReadDir(path)
    if err != nil {
       return false, err
    }
    return len(entries) == 0, nil
}

// removes old media segments and empty directories based on depthHours.
func CleanupArchive(outputDir string, depthHours int) {
    if depthHours <= 0 {
       return
    }

    now := time.Now().Local()
    currentHourStart := now.Truncate(time.Hour)
    minKeepHourEnd := currentHourStart.Add(-time.Duration(depthHours) * time.Hour)

    logging.Debugf("CleanupArchive: starting for %s, min_keep_hour_end=%s, depth_hours=%d",
       outputDir, minKeepHourEnd.Format("2006-01-02 15:04:05"), depthHours)

    currentYear := now.Year()
    currentMonth := int(now.Month())
    currentDay := now.Day()


    years, err := os.ReadDir(outputDir)
    if err != nil {
       logging.Warnf("CleanupArchive: failed to read %s: %v", outputDir, err)
       return
    }

    for _, ye := range years {
       if !ye.IsDir() {
          continue
       }
       yearStr := ye.Name()
       year, err := strconv.Atoi(yearStr)
       if err != nil || year < 1970 || year > currentYear+1 {
          continue
       }
       yearPath := filepath.Join(outputDir, yearStr)

       months, err := os.ReadDir(yearPath)
       if err != nil {
          continue
       }
       for _, me := range months {
          if !me.IsDir() {
             continue
          }
          monthStr := me.Name()
          month, err := strconv.Atoi(monthStr)
          if err != nil || month < 1 || month > 12 {
             continue
          }
          monthPath := filepath.Join(yearPath, monthStr)

          days, err := os.ReadDir(monthPath)
          if err != nil {
             continue
          }
          for _, de := range days {
             if !de.IsDir() {
                continue
             }
             dayStr := de.Name()
             day, err := strconv.Atoi(dayStr)
             if err != nil || day < 1 || day > 31 {
                continue
             }
             dayPath := filepath.Join(monthPath, dayStr)

             hours, err := os.ReadDir(dayPath)
             if err != nil {
                continue
             }
             for _, he := range hours {
                if !he.IsDir() {
                   continue
                }
                hourStr := he.Name()
                hour, err := strconv.Atoi(hourStr)
                if err != nil || hour < 0 || hour > 23 {
                   continue
                }
                hourPath := filepath.Join(dayPath, hourStr)

                dirTime := time.Date(year, time.Month(month), day, hour, 0, 0, 0, now.Location())
                hourEnd := dirTime.Add(time.Hour)
                if hourEnd.After(now) {
                   continue
                }

                if hourEnd.Unix() <= minKeepHourEnd.Unix() {
                   cmd := exec.Command("ionice", "-c3", "rm", "-rf", hourPath)
                   if err := cmd.Run(); err != nil {
                      logging.Warnf("CleanupArchive: failed to delete hour directory %s: %v", hourPath, err)
                    } else {
                      logging.Debugf("CleanupArchive: deleted hour directory %s", hourPath)
                    }
                }
             }
          }
       }
    }


    for _, ye := range years {
       if !ye.IsDir() {
          continue
       }
       yearStr := ye.Name()
       year, err := strconv.Atoi(yearStr)
       if err != nil || year < 1970 || year > currentYear+1 {
          continue
       }
       yearPath := filepath.Join(outputDir, yearStr)

       months, err := os.ReadDir(yearPath)
       if err != nil {
          continue
       }
       for _, me := range months {
          if !me.IsDir() {
             continue
          }
          monthStr := me.Name()
          month, err := strconv.Atoi(monthStr)
          if err != nil || month < 1 || month > 12 {
             continue
          }
          monthPath := filepath.Join(yearPath, monthStr)

          days, err := os.ReadDir(monthPath)
          if err != nil {
             continue
          }
          for _, de := range days {
             if !de.IsDir() {
                continue
             }
             dayStr := de.Name()
             day, err := strconv.Atoi(dayStr)
             if err != nil || day < 1 || day > 31 {
                continue
             }
             dayPath := filepath.Join(monthPath, dayStr)

             if year == currentYear && month == currentMonth && day == currentDay {
                continue
             }

             dayTime := time.Date(year, time.Month(month), day, 0, 0, 0, 0, now.Location())
             if dayTime.Unix() >= minKeepHourEnd.Unix() {
                continue
             }


             hours, err := os.ReadDir(dayPath)
             if err != nil {
                continue
             }
             for _, he := range hours {
                if !he.IsDir() {
                   continue
                }
                hourStr := he.Name()
                hour, err := strconv.Atoi(hourStr)
                if err != nil || hour < 0 || hour > 23 {
                   continue
                }
                hourPath := filepath.Join(dayPath, hourStr)

                hourTime := time.Date(year, time.Month(month), day, hour, 0, 0, 0, now.Location())
                if hourTime.Add(time.Hour).Unix() > minKeepHourEnd.Unix() || hourTime.After(now) {
                   continue
                }

                empty, err := dirIsEmpty(hourPath)
                if err == nil && empty {
                   if err := os.Remove(hourPath); err == nil {
                      logging.Debugf("CleanupArchive: deleted empty hour directory %s", hourPath)
                    } else if !os.IsNotExist(err) {
                      logging.Warnf("CleanupArchive: failed to delete empty hour directory %s: %v", hourPath, err)
                    }
                }
             }

             empty, err := dirIsEmpty(dayPath)
             if err == nil && empty {
                if err := os.Remove(dayPath); err == nil {
                   logging.Debugf("CleanupArchive: deleted empty day directory %s", dayPath)
                 } else if !os.IsNotExist(err) {
                   logging.Warnf("CleanupArchive: failed to delete empty day directory %s: %v", dayPath, err)
                 }
             }
          }


          if !(year == currentYear && month == currentMonth) {
             monthTime := time.Date(year, time.Month(month), 1, 0, 0, 0, 0, now.Location())
             if monthTime.AddDate(0, 1, 0).Unix() <= minKeepHourEnd.Unix() {
                empty, err := dirIsEmpty(monthPath)
                if err == nil && empty {
                   if err := os.Remove(monthPath); err == nil {
                      logging.Debugf("CleanupArchive: deleted empty month directory %s", monthPath)
                    } else if !os.IsNotExist(err) {
                      logging.Warnf("CleanupArchive: failed to delete empty month directory %s: %v", monthPath, err)
                    }
                }
             }
          }
       }


       if year != currentYear {
          yearTime := time.Date(year, 1, 1, 0, 0, 0, 0, now.Location())
          if yearTime.AddDate(1, 0, 0).Unix() <= minKeepHourEnd.Unix() {
             empty, err := dirIsEmpty(yearPath)
             if err == nil && empty {
                if err := os.Remove(yearPath); err == nil {
                   logging.Debugf("CleanupArchive: deleted empty year directory %s", yearPath)
                 } else if !os.IsNotExist(err) {
                   logging.Warnf("CleanupArchive: failed to delete empty year directory %s: %v", yearPath, err)
                 }
             }
          }
       }
    }
}
