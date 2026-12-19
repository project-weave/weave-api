package echo

import (
	"context"
	"log"
	"reflect"
	"strings"
	"time"

	"github.com/go-playground/validator/v10"
	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
	"github.com/project-weave/weave-api/src/internal/types/event"
)

type Server struct {
	login        *googleLogin
	calendar     *googleCalendar
	logger       *log.Logger
	server       *echo.Echo
	validate     *validator.Validate
	EventService event.EventService
}

func NewServer(logger *log.Logger, es event.EventService) *Server {
	e := echo.New()
	// Log only the route template, never an event link or OAuth query string.
	e.Use(middleware.RequestLoggerWithConfig(middleware.RequestLoggerConfig{
		LogMethod: true, LogRoutePath: true, LogStatus: true,
		LogValuesFunc: func(_ echo.Context, values middleware.RequestLoggerValues) error {
			logger.Printf("method=%s route=%s status=%d", values.Method, values.RoutePath, values.Status)
			return nil
		},
	}))
	e.Use(middleware.BodyLimit("2M"))
	e.Use(middleware.CORS())

	validator := validator.New()

	validator.RegisterTagNameFunc(func(fld reflect.StructField) string {
		name := strings.SplitN(fld.Tag.Get("json"), ",", 2)[0]
		if name == "-" {
			return ""
		}
		return name
	})

	// register event validators
	event.RegisterEventServiceValidators(validator)

	s := &Server{
		server:       e,
		logger:       logger,
		validate:     validator,
		EventService: es,
	}

	// register event routes
	s.RegisterEventRoutes()
	s.server.GET("/v1/auth/session", s.session, privateResponse)

	return s
}

func (s *Server) Start(addr string) error {
	return s.server.Start(addr)
}

func (s *Server) Shutdown() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s.server.Shutdown(ctx); err != nil {
		s.server.Logger.Fatal(err)
	}
}
