# Wave Twin development tasks

set shell := ["bash", "-uc"]

# Start the web interface on 127.0.0.1:8765
web *args:
    uv run wavetwin web {{args}}

# Start a local demo server without authentication using a scratch data folder
demo:
    uv run wavetwin web --no-auth --data-dir .wavetwin-demo-data

# Run the test suite
test *args:
    uv run pytest {{args}}

# Check formatting and lint
lint:
    uv run ruff check .
    uv run ruff format --check .

# Format the code
format:
    uv run ruff format .

# Type check with ty
typecheck:
    uv run ty check

# Run all checks and tests
check: lint typecheck test

# Build the wheel and source distribution
build:
    uv build

# Remove temporary build and tool artifacts
clean:
    rm -rf dist build *.egg-info .pytest_cache .ruff_cache .ty_cache .nicegui

# Show legacy CLI help
help:
    uv run wavetwin --help
