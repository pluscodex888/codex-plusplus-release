package errorregression

// New API's Gorm adapter already registers this driver as "sqlite". Importing
// modernc.org/sqlite alongside it would panic before the server can start.
import _ "github.com/glebarez/go-sqlite"
