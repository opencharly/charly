package hostsvc

// inproc.go — a pb.CharlyClient over a pb.CharlyServer in the same process. Unary rows call the
// server directly; streaming rows run the server's streaming method over channels.

import (
	"context"
	"fmt"
	"io"
	"runtime/debug"
	"sync"

	"google.golang.org/grpc"

	pb "github.com/opencharly/spec/proto"
)

type inprocClient struct{ srv pb.CharlyServer }

// NewInProcClient returns a client that calls srv in this process.
func NewInProcClient(srv pb.CharlyServer) pb.CharlyClient { return &inprocClient{srv: srv} }

func (c *inprocClient) Validate(ctx context.Context, in *pb.ValidateInput, _ ...grpc.CallOption) (*pb.ValidateOutput, error) {
	return c.srv.Validate(ctx, in)
}
func (c *inprocClient) Resolve(ctx context.Context, in *pb.ResolveInput, _ ...grpc.CallOption) (*pb.ResolveOutput, error) {
	return c.srv.Resolve(ctx, in)
}
func (c *inprocClient) Migrate(ctx context.Context, in *pb.MigrateInput, _ ...grpc.CallOption) (*pb.MigrateOutput, error) {
	return c.srv.Migrate(ctx, in)
}
func (c *inprocClient) Build(ctx context.Context, in *pb.BuildInput, _ ...grpc.CallOption) (*pb.BuildOutput, error) {
	return c.srv.Build(ctx, in)
}
func (c *inprocClient) Transition(ctx context.Context, in *pb.TransitionInput, _ ...grpc.CallOption) (*pb.TransitionOutput, error) {
	return c.srv.Transition(ctx, in)
}
func (c *inprocClient) Status(ctx context.Context, in *pb.StatusInput, _ ...grpc.CallOption) (*pb.StatusOutput, error) {
	return c.srv.Status(ctx, in)
}
func (c *inprocClient) Admit(ctx context.Context, in *pb.AdmitInput, _ ...grpc.CallOption) (*pb.AdmitOutput, error) {
	return c.srv.Admit(ctx, in)
}
func (c *inprocClient) Activate(ctx context.Context, in *pb.ActivateInput, _ ...grpc.CallOption) (*pb.ActivateOutput, error) {
	return c.srv.Activate(ctx, in)
}
func (c *inprocClient) Venue(ctx context.Context, in *pb.VenueInput, _ ...grpc.CallOption) (*pb.VenueOutput, error) {
	return c.srv.Venue(ctx, in)
}
func (c *inprocClient) Grant(ctx context.Context, in *pb.GrantInput, _ ...grpc.CallOption) (*pb.GrantOutput, error) {
	return c.srv.Grant(ctx, in)
}
func (c *inprocClient) Forward(ctx context.Context, in *pb.ForwardInput, _ ...grpc.CallOption) (*pb.ForwardOutput, error) {
	return c.srv.Forward(ctx, in)
}

func (c *inprocClient) Check(ctx context.Context, in *pb.CheckInput, _ ...grpc.CallOption) (*pb.CheckOutput, error) {
	return c.srv.Check(ctx, in)
}
func (c *inprocClient) Bind(ctx context.Context, in *pb.BindInput, _ ...grpc.CallOption) (*pb.BindOutput, error) {
	return c.srv.Bind(ctx, in)
}
func (c *inprocClient) Unbind(ctx context.Context, in *pb.UnbindInput, _ ...grpc.CallOption) (*pb.UnbindOutput, error) {
	return c.srv.Unbind(ctx, in)
}
func (c *inprocClient) Call(ctx context.Context, in *pb.CallInput, _ ...grpc.CallOption) (*pb.CallOutput, error) {
	return c.srv.Call(ctx, in)
}
func (c *inprocClient) Get(ctx context.Context, in *pb.GetInput, _ ...grpc.CallOption) (*pb.GetOutput, error) {
	return c.srv.Get(ctx, in)
}
func (c *inprocClient) Put(ctx context.Context, in *pb.PutInput, _ ...grpc.CallOption) (*pb.PutOutput, error) {
	return c.srv.Put(ctx, in)
}
func (c *inprocClient) Read(ctx context.Context, in *pb.ReadInput, _ ...grpc.CallOption) (*pb.ReadOutput, error) {
	return c.srv.Read(ctx, in)
}
func (c *inprocClient) Write(ctx context.Context, in *pb.WriteInput, _ ...grpc.CallOption) (*pb.WriteOutput, error) {
	return c.srv.Write(ctx, in)
}
func (c *inprocClient) Project(ctx context.Context, in *pb.ProjectInput, _ ...grpc.CallOption) (*pb.ProjectOutput, error) {
	return c.srv.Project(ctx, in)
}

func (c *inprocClient) Closure(ctx context.Context, in *pb.ClosureInput, _ ...grpc.CallOption) (*pb.ClosureOutput, error) {
	return c.srv.Closure(ctx, in)
}
func (c *inprocClient) Step(ctx context.Context, in *pb.StepInput, _ ...grpc.CallOption) (*pb.StepOutput, error) {
	return c.srv.Step(ctx, in)
}
func (c *inprocClient) Report(ctx context.Context, in *pb.ReportInput, _ ...grpc.CallOption) (*pb.ReportOutput, error) {
	return c.srv.Report(ctx, in)
}
func (c *inprocClient) List(ctx context.Context, in *pb.ListInput, _ ...grpc.CallOption) (*pb.ListOutput, error) {
	return c.srv.List(ctx, in)
}
func (c *inprocClient) Delete(ctx context.Context, in *pb.DeleteInput, _ ...grpc.CallOption) (*pb.DeleteOutput, error) {
	return c.srv.Delete(ctx, in)
}
func (c *inprocClient) Enumerate(ctx context.Context, in *pb.EnumerateInput, _ ...grpc.CallOption) (*pb.EnumerateOutput, error) {
	return c.srv.Enumerate(ctx, in)
}
func (c *inprocClient) Erase(ctx context.Context, in *pb.EraseInput, _ ...grpc.CallOption) (*pb.EraseOutput, error) {
	return c.srv.Erase(ctx, in)
}
func (c *inprocClient) Commit(ctx context.Context, in *pb.CommitInput, _ ...grpc.CallOption) (*pb.CommitOutput, error) {
	return c.srv.Commit(ctx, in)
}
func (c *inprocClient) Describe(ctx context.Context, in *pb.Empty, _ ...grpc.CallOption) (*pb.DescribeOutput, error) {
	return c.srv.Describe(ctx, in)
}
func (c *inprocClient) Shutdown(ctx context.Context, in *pb.Empty, _ ...grpc.CallOption) (*pb.Empty, error) {
	return c.srv.Shutdown(ctx, in)
}

var _ pb.CharlyClient = (*inprocClient)(nil)

// serverStream is a server-streaming row's server side (Realize, Log, Capture, Restore): Send
// queues a frame for the client; the grpc.ServerStream carries the call context.
type serverStream struct {
	grpc.ServerStream
	ctx    context.Context
	frames chan *pb.StreamFrame
	// err is written once by the goroutine that runs the server method, before frames closes.
	err chan error
}

func (s *serverStream) Context() context.Context { return s.ctx }
func (s *serverStream) Send(f *pb.StreamFrame) error {
	select {
	case s.frames <- f:
		return nil
	case <-s.ctx.Done():
		return s.ctx.Err()
	}
}

// serverStreamClient is the client side of the same call: Recv reads what the server sent, and the
// server method's own error is returned when the frames end.
type serverStreamClient struct {
	grpc.ClientStream
	ctx    context.Context
	frames chan *pb.StreamFrame
	err    chan error
	srvErr error
	closed bool
}

func (c *serverStreamClient) Context() context.Context { return c.ctx }
func (c *serverStreamClient) Recv() (*pb.StreamFrame, error) {
	f, ok := <-c.frames
	if ok {
		return f, nil
	}
	if !c.closed {
		c.closed = true
		c.srvErr = <-c.err
	}
	if c.srvErr != nil {
		return nil, c.srvErr
	}
	return nil, io.EOF
}

// startServerStream runs the server method in a goroutine and returns the client side.
func startServerStream(ctx context.Context, run func(s *serverStream) error) *serverStreamClient {
	s := &serverStream{ctx: ctx, frames: make(chan *pb.StreamFrame, 16), err: make(chan error, 1)}
	go func() {
		serr := run(s)
		s.err <- serr
		close(s.frames)
	}()
	return &serverStreamClient{ctx: ctx, frames: s.frames, err: s.err}
}

func (c *inprocClient) Realize(ctx context.Context, in *pb.RealizeInput, _ ...grpc.CallOption) (pb.Charly_RealizeClient, error) {
	return startServerStream(ctx, func(s *serverStream) error { return c.srv.Realize(in, s) }), nil
}
func (c *inprocClient) Log(ctx context.Context, in *pb.LogInput, _ ...grpc.CallOption) (pb.Charly_LogClient, error) {
	return startServerStream(ctx, func(s *serverStream) error { return c.srv.Log(in, s) }), nil
}
func (c *inprocClient) Capture(ctx context.Context, in *pb.CaptureInput, _ ...grpc.CallOption) (pb.Charly_CaptureClient, error) {
	return startServerStream(ctx, func(s *serverStream) error { return c.srv.Capture(in, s) }), nil
}
func (c *inprocClient) Restore(ctx context.Context, in *pb.RestoreInput, _ ...grpc.CallOption) (pb.Charly_RestoreClient, error) {
	return startServerStream(ctx, func(s *serverStream) error { return c.srv.Restore(in, s) }), nil
}

// bidiStream is a bidirectional row's server side (Run, Exec, Copy, Console): Recv reads what the client sent,
// Send queues a frame for the client.
type bidiStream struct {
	grpc.ServerStream
	ctx      context.Context
	toServer chan *pb.TerminalFrame
	toClient chan *pb.TerminalFrame
}

func (s *bidiStream) Context() context.Context { return s.ctx }
func (s *bidiStream) Send(f *pb.TerminalFrame) error {
	if err := s.ctx.Err(); err != nil {
		return err // also while there is room for a message
	}
	select {
	case s.toClient <- f:
		return nil
	case <-s.ctx.Done():
		return s.ctx.Err()
	}
}
func (s *bidiStream) Recv() (*pb.TerminalFrame, error) {
	select {
	case f, ok := <-s.toServer:
		if !ok {
			return nil, io.EOF
		}
		return f, nil
	case <-s.ctx.Done():
		return nil, s.ctx.Err()
	}
}

// bidiStreamClient is the client side of the same call.
type bidiStreamClient struct {
	grpc.ClientStream
	ctx      context.Context
	toServer chan *pb.TerminalFrame
	toClient chan *pb.TerminalFrame
	ended    <-chan struct{} // the server method has returned
	err      error           // what it returned, there once it has ended
	panicked string          // why it panicked, and where
	once     sync.Once
}

func (c *bidiStreamClient) Context() context.Context { return c.ctx }
func (c *bidiStreamClient) Send(f *pb.TerminalFrame) error {
	select {
	case c.toServer <- f:
		return nil
	case <-c.ctx.Done():
		return c.ctx.Err()
	case <-c.ended:
		return io.EOF // Recv says why it ended
	}
}
func (c *bidiStreamClient) CloseSend() error {
	c.once.Do(func() { close(c.toServer) })
	return nil
}
func (c *bidiStreamClient) Recv() (*pb.TerminalFrame, error) {
	select {
	case f := <-c.toClient:
		return f, nil
	case <-c.ended:
	}
	select {
	case f := <-c.toClient: // sent before the end
		return f, nil
	default:
	}
	if c.panicked != "" {
		panic(c.panicked)
	}
	if c.err != nil {
		return nil, c.err
	}
	return nil, io.EOF
}

// startBidiStream runs the server method in a goroutine and returns the client side. As over a socket, the context of the
// server side ends with the method. A panic of the method goes on in Recv, so that the caller can leave things as they
// were, as with a method that is called directly.
func startBidiStream(ctx context.Context, run func(s *bidiStream) error) *bidiStreamClient {
	served, end := context.WithCancel(ctx)
	s := &bidiStream{
		ctx:      served,
		toServer: make(chan *pb.TerminalFrame, 16),
		toClient: make(chan *pb.TerminalFrame, 16),
	}
	ended := make(chan struct{})
	cli := &bidiStreamClient{ctx: ctx, toServer: s.toServer, toClient: s.toClient, ended: ended}
	go func() {
		defer close(ended) // and toClient stays open: a message of a command that was cut may still wait
		defer end()
		defer func() {
			if why := recover(); why != nil {
				cli.panicked = fmt.Sprintf("%v\n\n%s", why, debug.Stack())
			}
		}()
		cli.err = run(s)
	}()
	return cli
}

func (c *inprocClient) Run(ctx context.Context, _ ...grpc.CallOption) (pb.Charly_RunClient, error) {
	return startBidiStream(ctx, func(s *bidiStream) error { return c.srv.Run(s) }), nil
}
func (c *inprocClient) Exec(ctx context.Context, _ ...grpc.CallOption) (pb.Charly_ExecClient, error) {
	return startBidiStream(ctx, func(s *bidiStream) error { return c.srv.Exec(s) }), nil
}
func (c *inprocClient) Copy(ctx context.Context, _ ...grpc.CallOption) (pb.Charly_CopyClient, error) {
	return startBidiStream(ctx, func(s *bidiStream) error { return c.srv.Copy(s) }), nil
}
func (c *inprocClient) Console(ctx context.Context, _ ...grpc.CallOption) (pb.Charly_ConsoleClient, error) {
	return startBidiStream(ctx, func(s *bidiStream) error { return c.srv.Console(s) }), nil
}
