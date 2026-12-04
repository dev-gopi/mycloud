# Protocol Buffers

Internal gRPC contracts for the scheduler-to-host-agent protocol will be introduced with the host-agent implementation. All privileged host operations must use a narrow, versioned command contract; never expose arbitrary shell execution.
