package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	"github.com/project-weave/weave-api/src/internal/echo"
	"github.com/project-weave/weave-api/src/internal/postgres"
	"github.com/spf13/viper"
)

type config struct {
	port int
}

func main() {
	var cfg config
	flag.IntVar(&cfg.port, "port", 8080, "server port")
	flag.Parse()

	logger := log.New(os.Stdout, "", log.Ldate|log.Ltime)

	viper.AutomaticEnv()
	var dsn string
	env := os.Getenv("ENV")

	switch env {
	case "DEV":
		logger.Println("Environment: DEV")
		viper.SetConfigFile(".env")
		err := viper.ReadInConfig()
		if err != nil {
			logger.Fatal(err)
		}
		dsn = viper.GetString("POSTGRES_DSN")
	case "PROD":
		logger.Println("Environment: PROD")
		dsn = os.Getenv("DATABASE_URL")
		m, err := migrate.New(
			"file:///usr/src/app/migrations",
			dsn)
		if err != nil {
			logger.Fatal(err)
		}

		logger.Println("Applying migration")

		if err := m.Up(); err != nil {
			if !errors.Is(err, migrate.ErrNoChange) {
				logger.Fatalf("Database migration failed: %v", err)
			}
		}
	default:
		logger.Fatal(errors.New("unknown environment"))
	}

	db := postgres.NewDB(dsn)
	err := db.Open()
	if err != nil {
		logger.Fatal(err)
	}

	defer db.Close()
	eventService := postgres.NewEventService(db)

	server := echo.NewServer(logger, eventService)
	if err := registerGoogle(server, postgres.NewAccountService(db)); err != nil {
		logger.Fatal(err)
	}

	go func() {
		if err := server.Start(fmt.Sprintf(":%d", cfg.port)); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Fatal(err)
		}
	}()
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, os.Interrupt)
	<-quit

	server.Shutdown()
}

// Login and Calendar may be enabled independently on the same web client.
// Keep accepting the original Calendar-only settings during rollout.
func registerGoogle(server *echo.Server, accounts *postgres.AccountService) error {
	config := echo.GoogleOAuthConfig{
		ClientID:     cmp.Or(viper.GetString("GOOGLE_CLIENT_ID"), viper.GetString("GOOGLE_CALENDAR_CLIENT_ID")),
		ClientSecret: cmp.Or(viper.GetString("GOOGLE_CLIENT_SECRET"), viper.GetString("GOOGLE_CALENDAR_CLIENT_SECRET")),
		CookieKey:    cmp.Or(viper.GetString("GOOGLE_COOKIE_KEY"), viper.GetString("GOOGLE_CALENDAR_COOKIE_KEY")),
	}
	login := viper.GetString("GOOGLE_LOGIN_REDIRECT_URI")
	calendar := viper.GetString("GOOGLE_CALENDAR_REDIRECT_URI")
	if calendar == "" && login == "" && config != (echo.GoogleOAuthConfig{}) {
		return errors.New("configure a Google login or Calendar redirect URI")
	}
	if calendar != "" {
		config.RedirectURI = calendar
		if err := server.RegisterGoogleCalendar(config); err != nil {
			return err
		}
	}
	if login != "" {
		config.RedirectURI = login
		if err := server.RegisterGoogleLogin(config, accounts); err != nil {
			return err
		}
	}
	return nil
}
