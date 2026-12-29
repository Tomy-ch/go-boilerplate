package module

import "go.uber.org/fx"

func provideGroup(group string, constructors ...any) fx.Option {
	opts := make([]fx.Option, len(constructors))
	for i, c := range constructors {
		opts[i] = fx.Provide(fx.Annotate(c, fx.ResultTags(`group:"`+group+`"`)))
	}

	return fx.Options(opts...)
}
