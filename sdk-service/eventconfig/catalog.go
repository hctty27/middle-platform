// Package eventconfig exposes the narrow, side-effect-free event configuration
// compiler and preview entry points for the SDK management service.
package eventconfig

import (
 "context"
 "errors"

 "hitall.com/middle-platform/sdk-service/internal/model"
 "hitall.com/middle-platform/sdk-service/internal/service"
)

type Queryer = service.EventQueryer

func Validate(ctx context.Context,q Queryer) error {return service.ValidateEventCatalog(ctx,q)}
func ValidateRule(mode string,schema []byte,event string,mapping []byte)error{return service.ValidateEventRule(mode,schema,event,mapping)}
func Preview(ctx context.Context,q Queryer,scope,channel string,body []byte)([]byte,error){return service.PreviewEvent(ctx,q,scope,channel,body)}
func IsConfigError(err error)bool{
 return errors.Is(err,model.ErrInvalidConfig)||errors.Is(err,model.ErrInvalidRoleEvent)||errors.Is(err,model.ErrUnsupportedGameEvent)||errors.Is(err,model.ErrInvalidServerEvent)||errors.Is(err,model.ErrUnsupportedServerEvent)||errors.Is(err,model.ErrInvalidChat)||errors.Is(err,model.ErrDisabled)
}
