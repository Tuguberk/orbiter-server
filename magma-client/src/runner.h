// runner.h - checks one Magma program and runs it in a child process.

#pragma once

#include <functional>
#include <string>

namespace magma_client {

struct MagmaOptions {
	std::string magma = "magma"; // a path, or a name to look up in PATH
	long memory_mb = 2000;
};

struct RunResult {
	enum Status { success, failure, stopped };
	Status status;
	std::string text; // success: the output file; failure: a message for the
	                  // user of the job, without local paths, at most 8 KiB
};

// Runs the program in a new private directory and returns the file that it
// wrote. Magma and all its children are killed at the time limit, and when
// keep_going, which is called several times per second, returns false.
// Throws std::runtime_error if Magma cannot be started; that message is for
// this machine only.
RunResult run_magma(const MagmaOptions &options, const std::string &code,
		long time_limit_seconds, const std::function<bool()> &keep_going);

}
