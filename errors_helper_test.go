package rtcloud

import "errors"

func errorsAs(err error, alvo **Error) bool { return errors.As(err, alvo) }
