module github.com/philip-soerensen/connect-local-failure-detector

go 1.26.11

require github.com/prusa3d/prusa-connect/sdk v0.0.0

require gopkg.in/yaml.v3 v3.0.1

replace github.com/prusa3d/prusa-connect/sdk => ./.core/sdk
