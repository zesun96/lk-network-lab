package runner

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The job has one non-inherited handle in the runner. Windows closes it on
// normal exit, crashes and forced termination, including when defers cannot run.
func trackChild(p *os.Process) (func(), error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	closeJob := func() { _ = windows.CloseHandle(job) }
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		closeJob()
		return nil, err
	}
	var assign error
	err = p.WithHandle(func(handle uintptr) { assign = windows.AssignProcessToJobObject(job, windows.Handle(handle)) })
	if err != nil {
		closeJob()
		return nil, err
	}
	if assign != nil {
		closeJob()
		return nil, assign
	}
	return closeJob, nil
}
