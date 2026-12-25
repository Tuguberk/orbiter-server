# Builds the client with any C++17 compiler. libcurl is the only library needed.

CXX      ?= c++
CXXFLAGS ?= -O2 -g
CURL_CFLAGS := $(shell curl-config --cflags 2>/dev/null)
CURL_LIBS   := $(shell curl-config --libs 2>/dev/null || echo -lcurl)

BUILD = $(CXX) -std=c++17 -Wall -Wextra $(CXXFLAGS) $(CURL_CFLAGS)
SANITIZE = -O1 -fsanitize=address,undefined -fno-sanitize-recover=all

PROGRAM = orbiter-magma-client
SOURCES = $(wildcard src/*.cpp)
HEADERS = $(wildcard src/*.h)
OBJECTS = $(SOURCES:src/%.cpp=build/%.o)

$(PROGRAM): $(OBJECTS)
	$(BUILD) -o $@ $(OBJECTS) $(LDFLAGS) $(CURL_LIBS)

build/%.o: src/%.cpp $(HEADERS)
	@mkdir -p build
	$(BUILD) -c -o $@ $<

$(PROGRAM)-sanitized: $(SOURCES) $(HEADERS)
	$(BUILD) $(SANITIZE) -o $@ $(SOURCES) $(LDFLAGS) $(CURL_LIBS)

test: $(PROGRAM)
	python3 test/run_tests.py ./$(PROGRAM)

# The same tests with the address and undefined-behaviour sanitizers.
test-sanitized: $(PROGRAM)-sanitized
	python3 test/run_tests.py ./$(PROGRAM)-sanitized

clean:
	rm -rf build $(PROGRAM) $(PROGRAM)-sanitized $(PROGRAM)*.dSYM

.PHONY: test test-sanitized clean
