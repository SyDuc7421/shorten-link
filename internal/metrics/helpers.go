package metrics

import "time"

func CacheHit()   { CacheRequests.WithLabelValues("hit").Inc() }
func CacheMiss()  { CacheRequests.WithLabelValues("miss").Inc() }
func CacheError() { CacheRequests.WithLabelValues("error").Inc() }

func Redirect(outcome string) { Redirects.WithLabelValues(outcome).Inc() }

func LinkCreated() { LinksCreated.Inc() }

func Login(result string) { Logins.WithLabelValues(result).Inc() }

func RateLimitRejected(action string) { RateLimited.WithLabelValues(action).Inc() }

func Publish(routingKey, result string) { Publishes.WithLabelValues(routingKey, result).Inc() }

func WorkerMessage(queue, result string, n int) {
	WorkerMessages.WithLabelValues(queue, result).Add(float64(n))
}

func ClickFlush(size int, d time.Duration, ok bool) {
	ClickBatchSize.Observe(float64(size))
	ClickFlushDuration.Observe(d.Seconds())
	result := "ok"
	if !ok {
		result = "error"
	}
	ClickFlushes.WithLabelValues(result).Inc()
}

func ExpiryScan(ok bool, at time.Time) {
	if !ok {
		ExpiryScans.WithLabelValues("error").Inc()
		return
	}
	ExpiryScans.WithLabelValues("ok").Inc()
	ExpiryScanLastSuccess.Set(float64(at.Unix()))
}
